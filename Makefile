.PHONY: all build build-server migrate-build compile-check docker-build docker-build-server docker-compile docker-compile-all \
        test test-server test-e2e test-pg lint hawk hawk-install lint-all tidy clean migrate jwt-keys \
        sim-setup sim-seed-db seed-personas run-broker-sim sim-login run-server run-auth run-wallet run-broker run-payout run-notif \
        compose-up compose-down compose-logs compose-logs-server compose-ps run-infra stop-infra swagger hooks

# ------------------------------------------------------------------------------
# Config & Variables
# ------------------------------------------------------------------------------
RACE_FLAG       ?= -race
CGO_ENABLED     ?= 0
GO_BUILD_FLAGS  ?= -trimpath -ldflags="-s -w -buildid="
GOHAWK          ?= $(shell which gohawk 2>/dev/null || echo $(shell go env GOPATH)/bin/gohawk)
HAWK_FLAGS      ?=

SERVICES     := auth-svc wallet-svc broker-svc payout-svc notification-svc
TEST_MODULES := pkg/core cmd/server cmd/migrate tools/broker-sim $(addprefix services/,$(SERVICES))
ALL_MODULES  := $(TEST_MODULES) migrations

all: build

# ------------------------------------------------------------------------------
# Build & Compilation
# ------------------------------------------------------------------------------
bin:
	@mkdir -p bin

build-server: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/zentrix-server ./cmd/server

migrate-build: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/migrate ./cmd/migrate

compile-check:
	@for mod in $(TEST_MODULES); do \
		(cd $$mod && go build -o /dev/null ./...) || exit 1; \
	done
	@echo "==> All modules compiled successfully!"

build: build-server migrate-build
	@for svc in $(SERVICES); do \
		CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/$$svc ./services/$$svc/cmd/main.go || exit 1; \
	done
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-sim ./tools/broker-sim
	@echo "==> All binaries built in bin/"

docker-compile: | bin
	@DOCKER_BUILDKIT=1 docker build --target export-bin --output bin/ .

docker-compile-all: | bin
	@DOCKER_BUILDKIT=1 docker build --target export-all-bin --output bin/ .

docker-build-server:
	@docker build -t zentrix/server:latest .

docker-build: docker-build-server
	@for svc in auth wallet broker payout notif; do \
		docker build --target runner-$$svc -t zentrix/$$svc-svc:latest . || exit 1; \
	done
	@docker build --target runner-migrate -t zentrix/migrate:latest .

# ------------------------------------------------------------------------------
# Testing & Quality Gates
# ------------------------------------------------------------------------------
test:
	@for mod in $(TEST_MODULES); do \
		echo "==> Testing $$mod..."; \
		(cd $$mod && go test $(RACE_FLAG) ./...) || exit 1; \
	done

test-server:
	@cd cmd/server && go test -v $(RACE_FLAG) ./...

test-e2e:
	@./scripts/test-e2e-monoservice.sh $${TARGET_URL:-http://127.0.0.1:8000}

test-e2e-full:
	@./scripts/test-e2e-full-flow.sh

test-pg:
	@test -n "$(PG_TEST_DSN)" || (echo "PG_TEST_DSN is required" && exit 1)
	@for svc in auth-svc broker-svc payout-svc; do \
		(cd services/$$svc && AUTH_PG_TEST_DSN="$(PG_TEST_DSN)" BROKER_PG_TEST_DSN="$(PG_TEST_DSN)" PAYOUT_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/) || exit 1; \
	done
	@cd pkg/core && OUTBOX_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./database/
	@cd services/notification-svc && NOTIFICATION_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/repository/

lint:
	@for mod in $(TEST_MODULES); do \
		(cd $$mod && go vet ./...) || exit 1; \
	done
	@echo "==> Vet checks passed!"

hawk-install:
	@if [ ! -x "$(GOHAWK)" ]; then \
		echo "==> Installing gohawk..."; \
		go install github.com/kojah/gohawk@latest; \
	fi

hawk: hawk-install
	@for mod in pkg/core $(addprefix services/,$(SERVICES)); do \
		echo "  -> Scanning $$mod..."; \
		(cd $$mod && $(GOHAWK) $(HAWK_FLAGS) ./...) || exit 1; \
	done
	@echo "==> Gohawk static analysis passed!"

lint-all: lint hawk

# ------------------------------------------------------------------------------
# Local Runtime & Dev
# ------------------------------------------------------------------------------
run-server: jwt-keys
	@AUTH_JWT_PRIVATE_KEY_FILE="$$(pwd)/.keys/jwt_private.pem" \
	 AUTH_JWT_PUBLIC_KEY_FILE="$$(pwd)/.keys/jwt_public.pem" \
	 go run ./cmd/server

run-auth:   ; @cd services/auth-svc && go run cmd/main.go
run-wallet: ; @cd services/wallet-svc && go run cmd/main.go
run-broker: ; @cd services/broker-svc && go run cmd/main.go
run-payout: ; @cd services/payout-svc && go run cmd/main.go
run-notif:  ; @cd services/notification-svc && go run cmd/main.go

migrate:
	@DB_HOST=$${DB_HOST:-localhost} \
	 DB_PORT=$${DB_PORT:-5433} \
	 DB_USER=$${DB_USER:-admin} \
	 DB_PASSWORD=$${DB_PASSWORD:-admin123} \
	 DB_NAME=$${DB_NAME:-zentrix} \
	 go run ./cmd/migrate

# ------------------------------------------------------------------------------
# Docker Compose & Infra
# ------------------------------------------------------------------------------
compose-up run-infra:   ; @docker compose up -d
compose-down stop-infra:; @docker compose down
compose-logs:           ; @docker compose logs -f
compose-logs-server:    ; @docker compose logs -f server-blue server-green
compose-ps:             ; @docker compose ps

# ------------------------------------------------------------------------------
# Tools & Utilities
# ------------------------------------------------------------------------------
jwt-keys:
	@mkdir -p .keys
	@test -f .keys/jwt_private.pem || openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out .keys/jwt_private.pem
	@openssl rsa -in .keys/jwt_private.pem -pubout -out .keys/jwt_public.pem 2>/dev/null
	@chmod 644 .keys/jwt_private.pem .keys/jwt_public.pem

sim-setup:
	@go run ./tools/broker-sim setup -dir .
	@$(MAKE) --no-print-directory sim-seed-db
	@$(MAKE) --no-print-directory seed-personas

sim-seed-db:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < .sim-seed.sql \
		&& echo "==> Seeded broker simulator tenant in Postgres" \
		|| (echo "!! Seeding failed: is Postgres running (make compose-up)?"; exit 1)

seed-personas:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < scripts/postgres/seed_personas.sql \
		&& echo "==> Seeded 3 demo personas (F0, F1, F2) in Postgres and purged redundant data" \
		|| (echo "!! Seeding failed: is Postgres running (make compose-up)?"; exit 1)

run-broker-sim:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim

sim-login:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim login $(CLIENT)

swagger:
	@for svc in $(SERVICES); do \
		(cd services/$$svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response) || exit 1; \
	done
	@echo "==> Swagger docs updated!"

tidy:
	@for mod in $(ALL_MODULES); do \
		(cd $$mod && go mod tidy) || exit 1; \
	done
	@echo "==> All modules tidied!"

hooks:
	@git config core.hooksPath scripts && chmod +x scripts/pre-commit scripts/pre-push
	@echo "==> Git pre-commit and pre-push hooks configured!"

clean:
	@rm -rf bin/

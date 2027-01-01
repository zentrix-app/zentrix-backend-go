.PHONY: all build build-server migrate-build compile-check docker-compile docker-build-server docker-build \
        dev dev-setup run-server migrate \
        compose-up compose-down compose-logs compose-logs-server compose-ps run-infra stop-infra \
        test test-server test-e2e test-e2e-full test-pg lint hawk hawk-install lint-all vulncheck monitoring-check \
        jwt-keys seed-admin seed-personas swagger tidy hooks clean

# ------------------------------------------------------------------------------
# Config & Variables
# ------------------------------------------------------------------------------
RACE_FLAG       ?= -race
# The race detector makes each bcrypt hash about 10 times slower. blowfish is its inner
# loop: pure computation with no goroutines, so only that package goes unchecked.
TEST_GCFLAGS    := -gcflags=golang.org/x/crypto/blowfish=-race=false
CGO_ENABLED     ?= 0
GO_BUILD_FLAGS  ?= -trimpath -ldflags="-s -w -buildid="
GOHAWK          ?= $(shell which gohawk 2>/dev/null || echo $(shell go env GOPATH)/bin/gohawk)
HAWK_FLAGS      ?=

SERVICES     := auth-svc wallet-svc payout-svc notification-svc
# Library modules have no cmd/, so they are tested but not in SERVICES
LIB_SERVICES := admin-svc ai-svc partner-svc compliance-svc
TEST_MODULES := pkg/core cmd/server cmd/migrate $(addprefix services/,$(SERVICES) $(LIB_SERVICES))
ALL_MODULES  := $(TEST_MODULES) migrations

all: build

# ------------------------------------------------------------------------------
# 1. Build & Compilation
# ------------------------------------------------------------------------------
bin:
	@mkdir -p bin

build-server: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/zentrix-server ./cmd/server

migrate-build: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/migrate ./cmd/migrate

build: build-server migrate-build
	@echo "==> Binaries built successfully in bin/ (zentrix-server, migrate)"

compile-check:
	@for mod in $(TEST_MODULES); do \
		(cd $$mod && go build -o /dev/null ./...) || exit 1; \
	done
	@echo "==> All modules compiled successfully!"

docker-compile: | bin
	@DOCKER_BUILDKIT=1 docker build --target export-bin --output bin/ .

docker-build-server:
	@docker build -t zentrix/server:latest .

docker-build: docker-build-server
	@docker build --target runner-migrate -t zentrix/migrate:latest .

# ------------------------------------------------------------------------------
# 2. Local Runtime & Dev
# ------------------------------------------------------------------------------
dev:
	@./scripts/dev.sh

dev-setup:
	@./scripts/dev.sh --setup-only

# The local tenant is the broker-sim of zentrix-broker; the server itself has no default broker.
run-server: jwt-keys
	@AUTH_JWT_PRIVATE_KEY_FILE="$$(pwd)/.keys/jwt_private.pem" \
	 AUTH_JWT_PUBLIC_KEY_FILE="$$(pwd)/.keys/jwt_public.pem" \
	 TENANT_ID="$${TENANT_ID:-00000000-0000-0000-0000-000000005101}" \
	 BROKER_CODE="$${BROKER_CODE:-sim}" \
	 BROKER_NAME="$${BROKER_NAME:-Zentrix Exchange}" \
	 SSO_ISSUER="$${SSO_ISSUER:-http://localhost:9100}" \
	 SSO_CLIENT_ID="$${SSO_CLIENT_ID:-zentrix-local}" \
	 go run ./cmd/server

migrate:
	@DB_HOST=$${DB_HOST:-localhost} \
	 DB_PORT=$${DB_PORT:-5433} \
	 DB_USER=$${DB_USER:-admin} \
	 DB_PASSWORD=$${DB_PASSWORD:-admin123} \
	 DB_NAME=$${DB_NAME:-zentrix} \
	 go run ./cmd/migrate

# ------------------------------------------------------------------------------
# 3. Docker Compose & Infra
# ------------------------------------------------------------------------------
compose-up run-infra:   ; @docker compose --profile local up -d
compose-down stop-infra:; @docker compose down
compose-logs:           ; @docker compose logs -f
compose-logs-server:    ; @docker compose logs -f server-blue server-green
compose-ps:             ; @docker compose ps

# ------------------------------------------------------------------------------
# 4. Testing & Quality Gates
# ------------------------------------------------------------------------------
test:
	@for mod in $(TEST_MODULES); do \
		echo "==> Testing $$mod..."; \
		(cd $$mod && go test $(RACE_FLAG) $(TEST_GCFLAGS) ./...) || exit 1; \
	done

test-server:
	@cd cmd/server && go test -v $(RACE_FLAG) ./...

test-e2e:
	@./scripts/test-e2e-monoservice.sh $${TARGET_URL:-http://127.0.0.1:8000}

test-e2e-full:
	@python3 scripts/test-e2e-full-flow.py

# Finds every pgintegration package and DSN variable, so a new one cannot be left out.
# Packages run one at a time because they share a database.
PG_TEST_PKGS = $(sort $(patsubst %/,%,$(dir $(shell grep -rl --include='*_test.go' '^//go:build pgintegration' cmd pkg services))))
PG_TEST_VARS = $(sort $(shell grep -rhoE --include='*_test.go' '[A-Z]+_PG_TEST_DSN' cmd pkg services))

test-pg:
	@test -n "$(PG_TEST_DSN)" || (echo "PG_TEST_DSN is required" && exit 1)
	@test -n "$(PG_TEST_PKGS)" || (echo "No pgintegration tests found" && exit 1)
	@for var in $(PG_TEST_VARS); do \
		export $$var="$(PG_TEST_DSN)"; \
	done; \
	for pkg in $(PG_TEST_PKGS); do \
		go test -tags pgintegration $(RACE_FLAG) $(TEST_GCFLAGS) -count=1 ./$$pkg || exit 1; \
	done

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
	@for mod in pkg/core $(addprefix services/,$(SERVICES) $(LIB_SERVICES)); do \
		echo "  -> Scanning $$mod..."; \
		(cd $$mod && $(GOHAWK) $(HAWK_FLAGS) ./...) || exit 1; \
	done
	@echo "==> Gohawk static analysis passed!"

lint-all: lint hawk

# Validates Prometheus and Alertmanager config and runs the alert rule tests (needs Docker)
monitoring-check:
	@./scripts/check-monitoring.sh

vulncheck:
	@for mod in $(TEST_MODULES); do \
		echo "  -> Checking vulnerabilities in $$mod..."; \
		(cd $$mod && go run golang.org/x/vuln/cmd/govulncheck@latest ./...) || exit 1; \
	done
	@echo "==> Govulncheck passed!"

# ------------------------------------------------------------------------------
# 5. Setup, Tools & Utilities
# ------------------------------------------------------------------------------
jwt-keys:
	@mkdir -p .keys
	@test -f .keys/jwt_private.pem || openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out .keys/jwt_private.pem
	@openssl rsa -in .keys/jwt_private.pem -pubout -out .keys/jwt_public.pem 2>/dev/null
	@chmod 600 .keys/jwt_private.pem
	@chmod 644 .keys/jwt_public.pem

seed-admin:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < scripts/postgres/seed_local_admin.sql

# Demo data only: DELETES every member, trade and balance, then writes three made-up personas.
seed-personas:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < scripts/postgres/seed_personas.sql \
		&& echo "==> Seeded 3 demo personas (F0, F1, F2) in Postgres and purged redundant data" \
		|| (echo "!! Seeding failed: is Postgres running (make compose-up)?"; exit 1)

swagger:
	@for svc in $(SERVICES) $(LIB_SERVICES); do \
		name=$${svc%-svc}; \
		(cd services/$$svc && if [ -f cmd/main.go ]; then main=cmd/main.go; else main=internal/http/swagger.go; fi && \
			swag init --instanceName $$name -g $$main --overridesFile ../../.swaggo -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/response && \
			for f in docs.go swagger.json swagger.yaml; do mv docs/$${name}_$$f docs/$$f || exit 1; done) || exit 1; \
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

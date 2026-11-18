.PHONY: all test test-server test-e2e test-pg build build-server docker-build docker-build-server docker-compile docker-compile-all lint hawk hawk-install lint-all tidy clean migrate migrate-build jwt-keys sim-setup sim-seed-db run-broker-sim sim-login run-infra stop-infra compose-up compose-down compose-logs compose-logs-server compose-ps run-server run-auth run-wallet run-broker run-payout run-notif swagger hooks

# Configurable race detector flag (defaults to -race, pass RACE_FLAG="" if CGO is not available)
RACE_FLAG ?= -race

# Compiler and linker flags for optimized, stripped, statically-linked binaries
CGO_ENABLED ?= 0
GO_BUILD_FLAGS ?= -trimpath -ldflags="-s -w -buildid="

# Path to gohawk binary (defaults to PATH or GOPATH/bin/gohawk)
GOHAWK ?= $(shell which gohawk 2>/dev/null || echo $(shell go env GOPATH)/bin/gohawk)
HAWK_FLAGS ?=
CURRENT_GOTOOLCHAIN ?= $(shell go version 2>/dev/null | awk '{print $$3}')

# Service and module definitions (DRY)
SERVICES := auth-svc wallet-svc broker-svc payout-svc notification-svc
TEST_MODULES := pkg/core cmd/server cmd/migrate tools/broker-sim $(addprefix services/,$(SERVICES))
ALL_MODULES := $(TEST_MODULES) migrations

# Default target
all: build

# Generate Swagger documentation for all services
swagger:
	@for svc in $(SERVICES); do \
		echo "==> Generating Swagger docs for $$svc..."; \
		(cd services/$$svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response) || exit 1; \
	done
	@echo "==> Swagger docs successfully generated!"

# Run all unit tests across all workspace modules
test:
	@for mod in $(TEST_MODULES); do \
		echo "==> Running tests in $$mod..."; \
		(cd $$mod && go test -v $(RACE_FLAG) ./...) || exit 1; \
	done
	@echo "==> All tests passed across all modules!"

# Run unit and integration tests only for cmd/server (Zentrix Monoservice)
test-server:
	@echo "==> Running tests in cmd/server..."
	@cd cmd/server && go test -v $(RACE_FLAG) ./...

# Run end-to-end smoke & integration verification against a running monoservice
test-e2e:
	@./scripts/test-e2e-monoservice.sh $${TARGET_URL:-http://127.0.0.1:8000}

# Real-Postgres tests (money paths). PG_TEST_DSN: a throwaway DB whose name contains "test", migrated with migrations/*.up.sql
test-pg:
	@test -n "$(PG_TEST_DSN)" || (echo "PG_TEST_DSN is required" && exit 1)
	@cd services/auth-svc && AUTH_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/
	@cd services/broker-svc && BROKER_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/
	@cd services/payout-svc && PAYOUT_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/

# Build only cmd/server (Zentrix Monoservice)
build-server:
	@mkdir -p bin
	@echo "==> Building cmd/server (Zentrix Monoservice)..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/zentrix-server ./cmd/server

# Build database migration tool
migrate-build:
	@mkdir -p bin
	@echo "==> Building cmd/migrate..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/migrate ./cmd/migrate

# Build binaries for all services and tools
build: build-server migrate-build
	@for svc in $(SERVICES); do \
		echo "==> Building services/$$svc..."; \
		CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/$$svc ./services/$$svc/cmd/main.go || exit 1; \
	done
	@echo "==> Building tools/broker-sim..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-sim ./tools/broker-sim
	@echo "==> All 8 binaries successfully built in bin/!"

# Build Docker image for zentrix-server (monoservice)
docker-build-server:
	@echo "==> Building Docker image for zentrix-server (monoservice)..."
	@docker build -t zentrix/server:latest .

# Build Docker images for all microservices, monoservice and migrate
docker-build: docker-build-server
	@for svc in $(SERVICES); do \
		echo "==> Building Docker image for $$svc..."; \
		docker build -f services/$$svc/Dockerfile -t zentrix/$$svc:latest . || exit 1; \
	done
	@echo "==> Building Docker image for migrate..."
	@docker build -f cmd/migrate/Dockerfile -t zentrix/migrate:latest .
	@echo "==> All 7 Docker images successfully built!"

# Build Linux binaries into bin/ using Docker BuildKit (Docker-as-a-Compiler, no local Go toolchain required)
docker-compile:
	@mkdir -p bin
	@echo "==> Compiling core binaries via Docker BuildKit into bin/..."
	@DOCKER_BUILDKIT=1 docker build --target export-bin --output bin/ .
	@echo "==> Core binaries successfully compiled and exported to bin/!"

docker-compile-all:
	@mkdir -p bin
	@echo "==> Compiling all 8 binaries via Docker BuildKit into bin/..."
	@DOCKER_BUILDKIT=1 docker build --target export-all-bin --output bin/ .
	@echo "==> All 8 binaries successfully compiled and exported to bin/!"

# Run go vet across all modules
lint:
	@echo "==> Running go vet across workspace..."
	@for mod in $(TEST_MODULES); do \
		(cd $$mod && go vet ./...) || exit 1; \
	done
	@echo "==> Vet checks passed!"

# Install gohawk static analysis tool if not present
hawk-install:
	@if [ ! -x "$(GOHAWK)" ]; then \
		echo "==> Installing gohawk with toolchain $(CURRENT_GOTOOLCHAIN)..."; \
		GOTOOLCHAIN=$(CURRENT_GOTOOLCHAIN) go install github.com/kojah/gohawk@latest; \
	else \
		echo "==> gohawk found at $(GOHAWK)"; \
	fi

# Run gohawk deep static analysis across production modules
hawk: hawk-install
	@echo "==> Running gohawk deep static analysis on pkg/core and microservices..."
	@for mod in pkg/core $(addprefix services/,$(SERVICES)); do \
		echo "  -> Analyzing $$mod..."; \
		(cd $$mod && $(GOHAWK) $(HAWK_FLAGS) ./...) || exit 1; \
	done
	@echo "==> Gohawk checks passed! Zero resource leaks & concurrency safety verified."

# Run all workspace linters and static analyzers (go vet + gohawk)
lint-all: lint hawk
	@echo "==> All static analysis checks passed successfully!"

# Run services locally
run-server: jwt-keys
	@echo "==> Starting Zentrix Monoservice on :8080..."
	@AUTH_JWT_PRIVATE_KEY_FILE="$$(pwd)/.keys/jwt_private.pem" \
	 AUTH_JWT_PUBLIC_KEY_FILE="$$(pwd)/.keys/jwt_public.pem" \
	 go run ./cmd/server

run-auth:
	@echo "==> Starting auth-svc on :8080..."
	@cd services/auth-svc && go run cmd/main.go

run-wallet:
	@echo "==> Starting wallet-svc on :8081..."
	@cd services/wallet-svc && go run cmd/main.go

run-broker:
	@echo "==> Starting broker-svc on :8082..."
	@cd services/broker-svc && go run cmd/main.go

run-payout:
	@echo "==> Starting payout-svc on :8083..."
	@cd services/payout-svc && go run cmd/main.go

run-notif:
	@echo "==> Starting notification-svc on :8084..."
	@cd services/notification-svc && go run cmd/main.go

# Tidy all module go.mod files
tidy:
	@echo "==> Tidying all Go modules..."
	@for mod in $(ALL_MODULES); do \
		echo "  -> Tidying $$mod..."; \
		(cd $$mod && go mod tidy) || exit 1; \
	done
	@echo "==> All modules tidied!"

# Run database migrations
migrate:
	@echo "==> Running database migrations..."
	@DB_HOST=$${DB_HOST:-localhost} \
	 DB_PORT=$${DB_PORT:-5433} \
	 DB_USER=$${DB_USER:-admin} \
	 DB_PASSWORD=$${DB_PASSWORD:-admin123} \
	 DB_NAME=$${DB_NAME:-zentrix} \
	 go run ./cmd/migrate

# Configure local git pre-commit hook
hooks:
	@git config core.hooksPath scripts
	@chmod +x scripts/pre-commit
	@echo "==> Git pre-commit hooks configured successfully!"

# Generate a local RS256 key pair for JWT (auth-svc signs, other services verify).
jwt-keys:
	@mkdir -p .keys
	@test -f .keys/jwt_private.pem || openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out .keys/jwt_private.pem
	@openssl rsa -in .keys/jwt_private.pem -pubout -out .keys/jwt_public.pem 2>/dev/null
	@chmod 644 .keys/jwt_private.pem .keys/jwt_public.pem
	@echo "==> Keys in .keys/. Export:"
	@echo "    export AUTH_JWT_PRIVATE_KEY_FILE=\"$$(pwd)/.keys/jwt_private.pem\"   # auth-svc"
	@echo "    export AUTH_JWT_PUBLIC_KEY_FILE=\"$$(pwd)/.keys/jwt_public.pem\"     # wallet-svc"

# --- Broker simulator (until a real broker is connected) ---
sim-setup:
	@go run ./tools/broker-sim setup -dir .
	@$(MAKE) --no-print-directory sim-seed-db

sim-seed-db:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < .sim-seed.sql \
		&& echo "==> Seeded tenant 'sim' and admin@sim.local (password in .sim.env)" \
		|| (echo "!! Seeding failed: is Postgres up (make compose-up) and has auth-svc run its migrations?"; exit 1)

run-broker-sim:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim

sim-login:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim login $(CLIENT)

# --- Docker Compose & Infrastructure Orchestration ---
run-infra compose-up:
	docker compose up -d

stop-infra compose-down:
	docker compose down

compose-logs:
	docker compose logs -f

compose-logs-server:
	docker compose logs -f server

compose-ps:
	docker compose ps

# Clean build artifacts
clean:
	rm -rf bin/

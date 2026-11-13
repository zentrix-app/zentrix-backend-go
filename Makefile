.PHONY: all test test-pg build docker-build lint hawk hawk-install lint-all tidy clean migrate migrate-build jwt-keys sim-setup sim-seed-db run-broker-sim sim-login run-infra stop-infra run-auth run-wallet run-broker run-payout run-notif swagger hooks kong-sync

# Configurable race detector flag (defaults to -race, pass RACE_FLAG="" if CGO is not available)
RACE_FLAG ?= -race

# Path to gohawk binary (defaults to PATH or GOPATH/bin/gohawk)
GOHAWK ?= $(shell which gohawk 2>/dev/null || echo $(shell go env GOPATH)/bin/gohawk)
HAWK_FLAGS ?=
CURRENT_GOTOOLCHAIN ?= $(shell go version 2>/dev/null | awk '{print $$3}')

# Generate Swagger documentation for all services
swagger:
	@echo "==> Generating Swagger docs for auth-svc..."
	@cd services/auth-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response
	@echo "==> Generating Swagger docs for wallet-svc..."
	@cd services/wallet-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response
	@echo "==> Generating Swagger docs for broker-svc..."
	@cd services/broker-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response
	@echo "==> Generating Swagger docs for payout-svc..."
	@cd services/payout-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response
	@echo "==> Generating Swagger docs for notification-svc..."
	@cd services/notification-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/contracts,../../pkg/core/contracts/brokerv1,../../pkg/core/response
	@echo "==> Swagger docs successfully generated!"

# Default target
all: build

# Run all unit tests across all workspace modules
test:
	@echo "==> Running tests in pkg/core..."
	@cd pkg/core && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in cmd/server..."
	@cd cmd/server && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in services/auth-svc..."
	@cd services/auth-svc && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in services/wallet-svc..."
	@cd services/wallet-svc && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in services/notification-svc..."
	@cd services/notification-svc && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in services/payout-svc..."
	@cd services/payout-svc && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in services/broker-svc..."
	@cd services/broker-svc && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in tools/broker-sim..."
	@cd tools/broker-sim && go test -v $(RACE_FLAG) ./...
	@echo "==> Running tests in cmd/migrate..."
	@cd cmd/migrate && go test -v $(RACE_FLAG) ./...
	@echo "==> All tests passed across all modules!"

# Real-Postgres tests (money paths). PG_TEST_DSN: a throwaway DB whose name contains "test", migrated with migrations/*.up.sql
test-pg:
	@test -n "$(PG_TEST_DSN)" || (echo "PG_TEST_DSN is required" && exit 1)
	@cd services/auth-svc && AUTH_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/
	@cd services/broker-svc && BROKER_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/
	@cd services/payout-svc && PAYOUT_PG_TEST_DSN="$(PG_TEST_DSN)" go test -tags pgintegration $(RACE_FLAG) -count=1 ./internal/service/

# Build binaries for all services and tools
build:
	@mkdir -p bin
	@echo "==> Building cmd/server (Zentrix Monoservice)..."
	@go build -o bin/zentrix-server ./cmd/server
	@echo "==> Building services/auth-svc..."
	@go build -o bin/auth-svc ./services/auth-svc/cmd/main.go
	@echo "==> Building services/wallet-svc..."
	@go build -o bin/wallet-svc ./services/wallet-svc/cmd/main.go
	@echo "==> Building services/broker-svc..."
	@go build -o bin/broker-svc ./services/broker-svc/cmd/main.go
	@echo "==> Building services/payout-svc..."
	@go build -o bin/payout-svc ./services/payout-svc/cmd/main.go
	@echo "==> Building services/notification-svc..."
	@go build -o bin/notification-svc ./services/notification-svc/cmd/main.go
	@echo "==> Building cmd/migrate..."
	@go build -o bin/migrate ./cmd/migrate
	@echo "==> Building tools/broker-sim..."
	@go build -o bin/broker-sim ./tools/broker-sim
	@echo "==> All 8 binaries successfully built in bin/!"

# Build Docker images for all microservices and migrate
docker-build:
	@echo "==> Building Docker image for auth-svc..."
	@docker build -f services/auth-svc/Dockerfile -t zentrix/auth-svc:latest .
	@echo "==> Building Docker image for wallet-svc..."
	@docker build -f services/wallet-svc/Dockerfile -t zentrix/wallet-svc:latest .
	@echo "==> Building Docker image for broker-svc..."
	@docker build -f services/broker-svc/Dockerfile -t zentrix/broker-svc:latest .
	@echo "==> Building Docker image for payout-svc..."
	@docker build -f services/payout-svc/Dockerfile -t zentrix/payout-svc:latest .
	@echo "==> Building Docker image for notification-svc..."
	@docker build -f services/notification-svc/Dockerfile -t zentrix/notification-svc:latest .
	@echo "==> Building Docker image for migrate..."
	@docker build -f cmd/migrate/Dockerfile -t zentrix/migrate:latest .
	@echo "==> All 6 Docker images successfully built!"

# Run go vet across all modules
lint:
	@echo "==> Running go vet across workspace..."
	@cd pkg/core && go vet ./...
	@cd cmd/server && go vet ./...
	@cd services/auth-svc && go vet ./...
	@cd services/wallet-svc && go vet ./...
	@cd services/broker-svc && go vet ./...
	@cd services/payout-svc && go vet ./...
	@cd services/notification-svc && go vet ./...
	@cd tools/broker-sim && go vet ./...
	@cd cmd/migrate && go vet ./...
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
	@echo "  -> Analyzing pkg/core..."
	@cd pkg/core && $(GOHAWK) $(HAWK_FLAGS) ./...
	@echo "  -> Analyzing services/auth-svc..."
	@cd services/auth-svc && $(GOHAWK) $(HAWK_FLAGS) ./...
	@echo "  -> Analyzing services/wallet-svc..."
	@cd services/wallet-svc && $(GOHAWK) $(HAWK_FLAGS) ./...
	@echo "  -> Analyzing services/broker-svc..."
	@cd services/broker-svc && $(GOHAWK) $(HAWK_FLAGS) ./...
	@echo "  -> Analyzing services/payout-svc..."
	@cd services/payout-svc && $(GOHAWK) $(HAWK_FLAGS) ./...
	@echo "  -> Analyzing services/notification-svc..."
	@cd services/notification-svc && $(GOHAWK) $(HAWK_FLAGS) ./...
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
	@echo "==> Tidying pkg/core..."
	@cd pkg/core && go mod tidy
	@echo "==> Tidying cmd/server..."
	@cd cmd/server && go mod tidy
	@echo "==> Tidying services/auth-svc..."
	@cd services/auth-svc && go mod tidy
	@echo "==> Tidying services/wallet-svc..."
	@cd services/wallet-svc && go mod tidy
	@echo "==> Tidying services/broker-svc..."
	@cd services/broker-svc && go mod tidy
	@echo "==> Tidying services/payout-svc..."
	@cd services/payout-svc && go mod tidy
	@echo "==> Tidying services/notification-svc..."
	@cd services/notification-svc && go mod tidy
	@cd tools/broker-sim && go mod tidy
	@echo "==> Tidying cmd/migrate..."
	@cd cmd/migrate && go mod tidy
	@echo "==> Tidying migrations..."
	@cd migrations && go mod tidy
	@echo "==> Modules tidied!"

# Run database migrations
migrate:
	@echo "==> Running database migrations..."
	@DB_HOST=$${DB_HOST:-localhost} \
	 DB_PORT=$${DB_PORT:-5433} \
	 DB_USER=$${DB_USER:-admin} \
	 DB_PASSWORD=$${DB_PASSWORD:-admin123} \
	 DB_NAME=$${DB_NAME:-zentrix} \
	 go run ./cmd/migrate

# Build database migration tool
migrate-build:
	@mkdir -p bin
	@echo "==> Building cmd/migrate..."
	@go build -o bin/migrate ./cmd/migrate

# Configure local git pre-commit hook
hooks:
	@git config core.hooksPath scripts
	@chmod +x scripts/pre-commit
	@echo "==> Git pre-commit hooks configured successfully!"

# Sync declarative config to Kong Gateway via decK
kong-sync:
	@test -f .keys/jwt_public.pem || $(MAKE) jwt-keys
	@DECK_ZENTRIX_JWT_PUBLIC_KEY="$$(cat .keys/jwt_public.pem 2>/dev/null)" \
	 DECK_REDIS_HOST=localhost \
	 DECK_REDIS_PASSWORD=redispass \
	 deck gateway sync --kong-addr http://localhost:8001 infra/kongs/kong.yml

# Generate a local RS256 key pair for JWT (auth-svc signs, wallet-svc/Kong verify).
# Production keys come from a secret manager, never from this target.
jwt-keys:
	@mkdir -p .keys
	@test -f .keys/jwt_private.pem || openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out .keys/jwt_private.pem
	@openssl rsa -in .keys/jwt_private.pem -pubout -out .keys/jwt_public.pem 2>/dev/null
	@chmod 600 .keys/jwt_private.pem
	@echo "==> Keys in .keys/. Export:"
	@echo "    export AUTH_JWT_PRIVATE_KEY_FILE=\"$$(pwd)/.keys/jwt_private.pem\"   # auth-svc"
	@echo "    export AUTH_JWT_PUBLIC_KEY_FILE=\"$$(pwd)/.keys/jwt_public.pem\"     # wallet-svc"

# --- Broker simulator (until a real broker is connected) ---
# 1. make run-infra, then make migrate.
# 2. make sim-setup: writes .sim.env + .sim-seed.sql and seeds the "sim" tenant and dev admin.
# 3. In every terminal: set -a && . ./.sim.env && set +a, then run the services and make run-broker-sim.
sim-setup:
	@go run ./tools/broker-sim setup -dir .
	@$(MAKE) --no-print-directory sim-seed-db

sim-seed-db:
	@docker exec -i zentrix-postgres psql -q -U admin -d zentrix -v ON_ERROR_STOP=1 < .sim-seed.sql \
		&& echo "==> Seeded tenant 'sim' and admin@sim.local (password in .sim.env)" \
		|| (echo "!! Seeding failed: is Postgres up (make run-infra) and has auth-svc run its migrations?"; exit 1)

run-broker-sim:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim

# Sign a simulated client in to auth-svc end to end: make sim-login CLIENT=sim-minh
sim-login:
	@test -f .sim.env || (echo "!! Run make sim-setup first"; exit 1)
	@set -a && . ./.sim.env && set +a && go run ./tools/broker-sim login $(CLIENT)

# Start local infrastructure (Postgres, Redis, Kafka)
run-infra:
	docker compose up -d

# Stop local infrastructure
stop-infra:
	docker compose down

# Clean build artifacts
clean:
	rm -rf bin/ migrate broker-sim auth-svc wallet-svc broker-svc payout-svc notification-svc

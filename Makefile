.PHONY: all test build lint tidy clean run-infra stop-infra run-auth run-wallet swagger

# Generate Swagger documentation for all services
swagger:
	@echo "==> Generating Swagger docs for auth-svc..."
	@cd services/auth-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Generating Swagger docs for wallet-svc..."
	@cd services/wallet-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Swagger docs successfully generated!"

# Default target
all: build

# Run all unit tests with race detector across all workspace modules
test:
	@echo "==> Running tests in pkg/core..."
	@cd pkg/core && go test -v -race ./...
	@echo "==> Running tests in services/auth-svc..."
	@cd services/auth-svc && go test -v ./...
	@echo "==> Running tests in services/wallet-svc..."
	@cd services/wallet-svc && go test -v ./...
	@echo "==> All tests passed!"

# Build binaries for all services
build:
	@echo "==> Building services/auth-svc..."
	@mkdir -p bin
	@go build -o bin/auth-svc ./services/auth-svc/cmd/main.go
	@echo "==> Building services/wallet-svc..."
	@go build -o bin/wallet-svc ./services/wallet-svc/cmd/main.go
	@echo "==> Binaries successfully built in bin/"

# Run go vet across all modules
lint:
	@echo "==> Running go vet across workspace..."
	@cd pkg/core && go vet ./...
	@cd services/auth-svc && go vet ./...
	@cd services/wallet-svc && go vet ./...
	@echo "==> Vet checks passed!"

# Run services locally
run-auth:
	@echo "==> Starting auth-svc on :8080..."
	@cd services/auth-svc && go run cmd/main.go

run-wallet:
	@echo "==> Starting wallet-svc on :8081..."
	@cd services/wallet-svc && go run cmd/main.go

# Tidy all module go.mod files
tidy:
	@echo "==> Tidying pkg/core..."
	@cd pkg/core && go mod tidy
	@echo "==> Tidying services/auth-svc..."
	@cd services/auth-svc && go mod tidy
	@echo "==> Tidying services/wallet-svc..."
	@cd services/wallet-svc && go mod tidy
	@echo "==> Modules tidied!"


# Start local infrastructure (Postgres, Redis, Kafka)
run-infra:
	docker compose up -d

# Stop local infrastructure
stop-infra:
	docker compose down

# Clean build artifacts
clean:
	rm -rf bin/

.PHONY: all test build lint tidy clean run-infra stop-infra run-auth run-wallet run-broker run-payout run-notif swagger

# Generate Swagger documentation for all services
swagger:
	@echo "==> Generating Swagger docs for auth-svc..."
	@cd services/auth-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Generating Swagger docs for wallet-svc..."
	@cd services/wallet-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Generating Swagger docs for broker-svc..."
	@cd services/broker-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Generating Swagger docs for payout-svc..."
	@cd services/payout-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
	@echo "==> Generating Swagger docs for notification-svc..."
	@cd services/notification-svc && swag init -g cmd/main.go -o docs --dir ./,../../pkg/core/response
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
	@echo "==> Running tests in services/notification-svc..."
	@cd services/notification-svc && go test -v ./...
	@echo "==> Running tests in services/payout-svc..."
	@cd services/payout-svc && go test -v ./...
	@echo "==> Running tests in services/broker-svc..."
	@cd services/broker-svc && go test -v ./...
	@echo "==> All tests passed across all 5 microservices!"

# Build binaries for all services
build:
	@mkdir -p bin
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
	@echo "==> All 5 binaries successfully built in bin/!"

# Run go vet across all modules
lint:
	@echo "==> Running go vet across workspace..."
	@cd pkg/core && go vet ./...
	@cd services/auth-svc && go vet ./...
	@cd services/wallet-svc && go vet ./...
	@cd services/broker-svc && go vet ./...
	@cd services/payout-svc && go vet ./...
	@cd services/notification-svc && go vet ./...
	@echo "==> Vet checks passed!"

# Run services locally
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

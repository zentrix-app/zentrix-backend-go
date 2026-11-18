# syntax=docker/dockerfile:1.7

# ------------------------------------------------------------------------------
# Stage 1: Base Source & Cached Go Dependencies
# ------------------------------------------------------------------------------
FROM golang:1.27.3-alpine AS base-src

WORKDIR /src

# Pre-fetch dependencies with layer caching
COPY pkg/core/go.mod pkg/core/go.sum ./pkg/core/
COPY migrations/go.mod ./migrations/
COPY services/auth-svc/go.mod services/auth-svc/go.sum ./services/auth-svc/
COPY services/wallet-svc/go.mod services/wallet-svc/go.sum ./services/wallet-svc/
COPY services/broker-svc/go.mod services/broker-svc/go.sum ./services/broker-svc/
COPY services/payout-svc/go.mod services/payout-svc/go.sum ./services/payout-svc/
COPY services/notification-svc/go.mod services/notification-svc/go.sum ./services/notification-svc/
COPY cmd/server/go.mod cmd/server/go.sum ./cmd/server/
COPY cmd/migrate/go.mod cmd/migrate/go.sum ./cmd/migrate/
COPY tools/broker-sim/go.mod tools/broker-sim/go.sum ./tools/broker-sim/

WORKDIR /src/cmd/server
RUN GOWORK=off go mod download

# Copy full source tree
WORKDIR /src
COPY pkg/core/ ./pkg/core/
COPY migrations/ ./migrations/
COPY services/auth-svc/ ./services/auth-svc/
COPY services/wallet-svc/ ./services/wallet-svc/
COPY services/broker-svc/ ./services/broker-svc/
COPY services/payout-svc/ ./services/payout-svc/
COPY services/notification-svc/ ./services/notification-svc/
COPY cmd/server/ ./cmd/server/
COPY cmd/migrate/ ./cmd/migrate/
COPY tools/broker-sim/ ./tools/broker-sim/

# ------------------------------------------------------------------------------
# Stage 2: Compilation Targets
# ------------------------------------------------------------------------------
# 2.1 Build Zentrix Monoservice
FROM base-src AS build-server
WORKDIR /src/cmd/server
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/zentrix-server \
    .

# 2.2 Build Database Migration CLI
FROM base-src AS build-migrate
WORKDIR /src/cmd/migrate
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/migrate \
    .

# 2.3 Build Broker Simulator CLI
FROM base-src AS build-sim
WORKDIR /src/tools/broker-sim
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/broker-sim \
    .

# 2.4 Build Standalone Microservices (Optional compile targets)
FROM base-src AS build-auth
WORKDIR /src/services/auth-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -buildid=" -o /out/auth-svc ./cmd

FROM base-src AS build-wallet
WORKDIR /src/services/wallet-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -buildid=" -o /out/wallet-svc ./cmd

FROM base-src AS build-broker
WORKDIR /src/services/broker-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -buildid=" -o /out/broker-svc ./cmd

FROM base-src AS build-payout
WORKDIR /src/services/payout-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -buildid=" -o /out/payout-svc ./cmd

FROM base-src AS build-notif
WORKDIR /src/services/notification-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -buildid=" -o /out/notification-svc ./cmd

# ------------------------------------------------------------------------------
# Stage 3: Docker-as-a-Compiler Export Stages (BuildKit Output)
# ------------------------------------------------------------------------------
# Usage (Essential binaries):
#   DOCKER_BUILDKIT=1 docker build --target export-bin --output bin/ .
FROM scratch AS export-bin
COPY --from=build-server /out/zentrix-server /zentrix-server
COPY --from=build-migrate /out/migrate /migrate
COPY --from=build-sim /out/broker-sim /broker-sim

# Usage (All 8 binaries):
#   DOCKER_BUILDKIT=1 docker build --target export-all-bin --output bin/ .
FROM scratch AS export-all-bin
COPY --from=build-server /out/zentrix-server /zentrix-server
COPY --from=build-migrate /out/migrate /migrate
COPY --from=build-sim /out/broker-sim /broker-sim
COPY --from=build-auth /out/auth-svc /auth-svc
COPY --from=build-wallet /out/wallet-svc /wallet-svc
COPY --from=build-broker /out/broker-svc /broker-svc
COPY --from=build-payout /out/payout-svc /payout-svc
COPY --from=build-notif /out/notification-svc /notification-svc

# ------------------------------------------------------------------------------
# Stage 4: Production Runtime Image (Default Target)
# ------------------------------------------------------------------------------
FROM alpine:3.22 AS runner

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 zentrix \
    && adduser -S -D -H -u 10001 -G zentrix zentrix \
    && mkdir -p /app/configs /app/log /app/.keys \
    && chown -R zentrix:zentrix /app

WORKDIR /app

COPY --from=build-server --chown=zentrix:zentrix /out/zentrix-server /app/zentrix-server

USER 10001:10001

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD wget -q -T 2 -O /dev/null http://127.0.0.1:8080/health || exit 1

ENTRYPOINT ["/app/zentrix-server"]

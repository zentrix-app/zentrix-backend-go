# syntax=docker/dockerfile:1.7

FROM golang:1.27.3-alpine AS builder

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

WORKDIR /src/cmd/server
RUN GOWORK=off go mod download

# Copy source code and build statically linked binary
WORKDIR /src
COPY pkg/core/ ./pkg/core/
COPY migrations/ ./migrations/
COPY services/auth-svc/ ./services/auth-svc/
COPY services/wallet-svc/ ./services/wallet-svc/
COPY services/broker-svc/ ./services/broker-svc/
COPY services/payout-svc/ ./services/payout-svc/
COPY services/notification-svc/ ./services/notification-svc/
COPY cmd/server/ ./cmd/server/

WORKDIR /src/cmd/server
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/zentrix-server \
    .

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 zentrix \
    && adduser -S -D -H -u 10001 -G zentrix zentrix \
    && mkdir -p /app/configs /app/log /app/.keys \
    && chown -R zentrix:zentrix /app

WORKDIR /app

COPY --from=builder --chown=zentrix:zentrix /out/zentrix-server /app/zentrix-server

USER 10001:10001

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD wget -q -T 2 -O /dev/null http://127.0.0.1:8080/health || exit 1

ENTRYPOINT ["/app/zentrix-server"]

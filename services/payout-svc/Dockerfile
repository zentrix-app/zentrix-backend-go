# syntax=docker/dockerfile:1.7

FROM golang:1.27.3-alpine AS builder

WORKDIR /src

# Pre-fetch dependencies with layer caching
COPY pkg/core/go.mod pkg/core/go.sum ./pkg/core/
COPY services/payout-svc/go.mod services/payout-svc/go.sum ./services/payout-svc/

WORKDIR /src/services/payout-svc
RUN GOWORK=off go mod download

# Copy source code and build statically linked binary
WORKDIR /src
COPY pkg/core/ ./pkg/core/
COPY services/payout-svc/ ./services/payout-svc/

WORKDIR /src/services/payout-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/payout-svc \
    ./cmd

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 payout \
    && adduser -S -D -H -u 10001 -G payout payout \
    && mkdir -p /app/configs /app/log \
    && chown -R payout:payout /app

WORKDIR /app

COPY --from=builder --chown=payout:payout /out/payout-svc /app/payout-svc

USER 10001:10001

EXPOSE 8083

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD wget -q -T 2 -O /dev/null http://127.0.0.1:8083/health || exit 1

ENTRYPOINT ["/app/payout-svc"]

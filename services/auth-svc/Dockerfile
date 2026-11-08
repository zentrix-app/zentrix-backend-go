# syntax=docker/dockerfile:1.7

FROM golang:1.27.3-alpine AS builder

WORKDIR /src

# Pre-fetch dependencies with layer caching
COPY pkg/core/go.mod pkg/core/go.sum ./pkg/core/
COPY services/auth-svc/go.mod services/auth-svc/go.sum ./services/auth-svc/

WORKDIR /src/services/auth-svc
RUN GOWORK=off go mod download

# Copy source code and build statically linked binary
WORKDIR /src
COPY pkg/core/ ./pkg/core/
COPY services/auth-svc/ ./services/auth-svc/

WORKDIR /src/services/auth-svc
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/auth-svc \
    ./cmd

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 auth \
    && adduser -S -D -H -u 10001 -G auth auth \
    && mkdir -p /app/configs /app/log \
    && chown -R auth:auth /app

WORKDIR /app

COPY --from=builder --chown=auth:auth /out/auth-svc /app/auth-svc

USER 10001:10001

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD wget -q -T 2 -O /dev/null http://127.0.0.1:8080/health || exit 1

ENTRYPOINT ["/app/auth-svc"]

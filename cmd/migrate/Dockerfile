# syntax=docker/dockerfile:1.7

FROM golang:1.27.3-alpine AS builder

WORKDIR /src

# Pre-fetch dependencies with layer caching
COPY pkg/core/go.mod pkg/core/go.sum ./pkg/core/
COPY migrations/go.mod migrations/ ./migrations/
COPY cmd/migrate/go.mod cmd/migrate/go.sum ./cmd/migrate/

WORKDIR /src/cmd/migrate
RUN GOWORK=off go mod download

# Copy source code and build statically linked binary
WORKDIR /src
COPY pkg/core/ ./pkg/core/
COPY cmd/migrate/ ./cmd/migrate/

WORKDIR /src/cmd/migrate
RUN GOWORK=off CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -buildid=" \
    -o /out/migrate \
    .

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 migrate \
    && adduser -S -D -H -u 10001 -G migrate migrate \
    && mkdir -p /app/configs /app/log \
    && chown -R migrate:migrate /app

WORKDIR /app

COPY --from=builder --chown=migrate:migrate /out/migrate /app/migrate

USER 10001:10001

ENTRYPOINT ["/app/migrate"]

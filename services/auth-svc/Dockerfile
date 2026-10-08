# syntax=docker/dockerfile:1.7

FROM golang:1.26.1-alpine AS builder

WORKDIR /src

RUN apk add --no-cache ca-certificates git

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build \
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

ENV AUTH_HEALTHCHECK_URL=http://127.0.0.1:8080/health

HEALTHCHECK --interval=30s --timeout=3s --start-period=15s --retries=3 \
    CMD wget -q -T 2 -O /dev/null "$AUTH_HEALTHCHECK_URL" || exit 1

ENTRYPOINT ["/app/auth-svc"]

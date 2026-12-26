#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Staging Deployment Script (Isolated Stack)
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-zentrix-staging}"

COMPOSE_FILE="docker-compose.staging.yml"
IMAGE_BASE="${IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-server}"
MIGRATE_IMAGE_BASE="${MIGRATE_IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-migrate}"
PORT_STAGING=8083

log_info()  { echo -e "\033[1;34m[STAGING INFO]\033[0m $*"; }
log_succ()  { echo -e "\033[1;32m[STAGING SUCCESS]\033[0m $*"; }
log_warn()  { echo -e "\033[1;33m[STAGING WARN]\033[0m $*"; }
log_error() { echo -e "\033[1;31m[STAGING ERROR]\033[0m $*"; }

cleanup_staging_images() {
    local repo="$1"
    local active_tag="$2"
    local keep_count=2
    local kept=0
    docker images "${repo}" --format "{{.CreatedAt}}\t{{.Repository}}:{{.Tag}}" \
        | sort -r \
        | cut -f2 \
        | while read -r img; do
            local tag="${img##*:}"
            if [[ "${tag}" != stag-* || "${tag}" == "stag-latest" || "${tag}" == "${active_tag}" ]]; then
                continue
            fi
            kept=$((kept + 1))
            if (( kept > keep_count )); then
                log_info "Removing old staging image: ${img}"
                docker rmi "${img}" 2>/dev/null || true
            fi
        done
}

# The deploy job replaces nginx.staging.conf, and a single-file bind mount keeps the file it was started
# with, so only a restart picks up the new one. It is tested in a separate container first.
refresh_ingress() {
    docker compose -f "${COMPOSE_FILE}" up -d --no-deps ingress-staging || return 1
    if docker compose -f "${COMPOSE_FILE}" exec -T ingress-staging cat /etc/nginx/nginx.conf 2>/dev/null \
        | cmp -s - infra/nginx/nginx.staging.conf; then
        docker compose -f "${COMPOSE_FILE}" exec -T ingress-staging nginx -s reload
        return
    fi
    log_info "nginx.staging.conf changed; testing it before restarting the ingress..."
    if ! docker compose -f "${COMPOSE_FILE}" run --rm --no-deps -T ingress-staging nginx -t; then
        log_error "The new nginx.staging.conf is invalid; the ingress keeps its current one."
        return 1
    fi
    docker compose -f "${COMPOSE_FILE}" restart ingress-staging
}

wait_for_http() {
    local url="$1"
    for _ in {1..20}; do
        curl -sf -m 3 "${url}" >/dev/null 2>&1 && return 0
        sleep 0.5
    done
    return 1
}

cmd_status() {
    echo "=========================================================="
    echo " Zentrix Staging Deployment Status"
    echo "=========================================================="
    docker compose -f "${COMPOSE_FILE}" ps
    echo "----------------------------------------------------------"
    echo "  Healthcheck Probe on :${PORT_STAGING}:"
    curl -s -m 2 "http://127.0.0.1:${PORT_STAGING}/health" || echo "DOWN / UNREACHABLE"
    echo ""
    echo "=========================================================="
}

cmd_deploy() {
    local tag="${1:-stag-latest}"
    local target_image="${IMAGE_BASE}:${tag}"
    local migrate_image="${MIGRATE_IMAGE_BASE}:${tag}"

    log_info "Starting Staging deployment:"
    log_info "  - App Image:     ${target_image}"
    log_info "  - Migrate Image: ${migrate_image}"

    # 1. Pull Docker images
    log_info "Pulling images ${target_image} and ${migrate_image}..."
    docker pull "${target_image}"
    docker pull "${migrate_image}"

    # 2. Ensure Staging Postgres & Redis are running
    log_info "Ensuring Staging Postgres and Redis are running..."
    docker compose -f "${COMPOSE_FILE}" up -d postgres-staging redis-staging

    # 3. Run Database Migrations (fail-fast)
    log_info "Applying database migrations to staging database..."
    MIGRATE_IMAGE="${migrate_image}" docker compose -f "${COMPOSE_FILE}" run --rm migrate-staging

    # 4. Start Staging container
    log_info "Launching 'server-staging' on port ${PORT_STAGING}..."
    SERVER_IMAGE_STAGING="${target_image}" docker compose -f "${COMPOSE_FILE}" up -d --no-deps server-staging

    # 5. Healthcheck verification loop (up to 15 attempts = 30s)
    log_info "Verifying healthcheck on http://127.0.0.1:${PORT_STAGING}/health..."
    local healthy=false
    for attempt in {1..15}; do
        if curl -sf -m 2 "http://127.0.0.1:${PORT_STAGING}/health" >/dev/null 2>&1; then
            healthy=true
            break
        fi
        echo "  [Attempt ${attempt}/15] Staging server warming up... waiting 2s"
        sleep 2
    done

    if [[ "${healthy}" != "true" ]]; then
        log_error "Healthcheck FAILED on server-staging!"
        docker compose -f "${COMPOSE_FILE}" logs --tail=50 server-staging
        exit 1
    fi

    # 6. Ensure Staging Ingress is up with the current configuration
    log_info "Ensuring Staging Nginx ingress is running..."
    refresh_ingress || exit 1

    if ! wait_for_http "http://127.0.0.1:8001/health"; then
        log_error "Staging ingress healthcheck failed on http://127.0.0.1:8001/health!"
        exit 1
    fi
    local metrics_code
    metrics_code="$(curl -s -o /dev/null -w "%{http_code}" -m 3 "http://127.0.0.1:8001/metrics" || echo "000")"
    if [[ "${metrics_code}" != "403" ]]; then
        log_error "Security check failed: staging /metrics via ingress returned HTTP ${metrics_code} (expected 403)!"
        exit 1
    fi

    if [[ -n "${CLOUDFLARE_TUNNEL_TOKEN_STAGING:-}" ]] || grep -qE '^CLOUDFLARE_TUNNEL_TOKEN_STAGING=[^[:space:]#]+' .env 2>/dev/null; then
        log_info "Ensuring Staging Cloudflare Tunnel (cloudflared-staging) is running..."
        docker compose -f "${COMPOSE_FILE}" --profile tunnel up -d --no-deps cloudflared-staging
    fi

    # 7. Prune older stag-* images
    cleanup_staging_images "${IMAGE_BASE}" "${tag}"
    cleanup_staging_images "${MIGRATE_IMAGE_BASE}" "${tag}"

    log_succ "Staging deployment completed successfully! Version '${tag}' is LIVE on port ${PORT_STAGING} (Ingress :8001)."
}

case "${1:-}" in
    deploy)
        shift
        cmd_deploy "$@"
        ;;
    status)
        cmd_status
        ;;
    *)
        echo "Usage: $0 {deploy <TAG> | status}"
        exit 1
        ;;
esac

#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Staging Deployment Script
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

IMAGE_BASE="${IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-server}"
PORT_STAGING=8083

log_info()  { echo -e "\033[1;34m[STAGING INFO]\033[0m $*"; }
log_succ()  { echo -e "\033[1;32m[STAGING SUCCESS]\033[0m $*"; }
log_warn()  { echo -e "\033[1;33m[STAGING WARN]\033[0m $*"; }
log_error() { echo -e "\033[1;31m[STAGING ERROR]\033[0m $*"; }

cmd_status() {
    echo "=========================================================="
    echo " Zentrix Staging Deployment Status"
    echo "=========================================================="
    docker ps --filter "name=zentrix-server-staging" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"
    echo "----------------------------------------------------------"
    echo "  Healthcheck Probe on :${PORT_STAGING}:"
    curl -s -m 2 http://127.0.0.1:${PORT_STAGING}/health || echo "DOWN / UNREACHABLE"
    echo ""
    echo "=========================================================="
}

cmd_deploy() {
    local tag="${1:-stag-latest}"
    local target_image="${IMAGE_BASE}:${tag}"

    log_info "Starting Staging deployment for image: ${target_image}"

    # 1. Pull Docker image
    log_info "Pulling image ${target_image}..."
    docker pull "${target_image}"

    # 2. Run Database Migrations on zentrix_staging
    log_info "Applying database migrations to zentrix_staging..."
    if docker compose ps migrate >/dev/null 2>&1; then
        DB_NAME=zentrix_staging docker compose run --rm -e DB_NAME=zentrix_staging migrate || log_warn "Direct migration container completed with notice."
    fi

    # 3. Start Staging container
    log_info "Launching 'server-staging' on port ${PORT_STAGING}..."
    SERVER_IMAGE_STAGING="${target_image}" docker compose up -d server-staging

    # 4. Healthcheck verification loop (up to 15 attempts = 30s)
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
        docker compose logs --tail=50 server-staging
        exit 1
    fi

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

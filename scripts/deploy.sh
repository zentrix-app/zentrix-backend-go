#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Zero-Downtime Blue/Green Deployment & Rollback Script
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-zentrix-prod}"

IMAGE_BASE="${IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-server}"
MIGRATE_IMAGE_BASE="${MIGRATE_IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-migrate}"
UPSTREAM_CONF="infra/nginx/conf.d/upstream.conf"
STATE_FILE=".deploy_state"

PORT_BLUE=8081
PORT_GREEN=8082

# ------------------------------------------------------------------------------
# Helper Functions
# ------------------------------------------------------------------------------
log_info()  { echo -e "\033[1;34m[INFO]\033[0m $*"; }
log_succ()  { echo -e "\033[1;32m[SUCCESS]\033[0m $*"; }
log_warn()  { echo -e "\033[1;33m[WARN]\033[0m $*"; }
log_error() { echo -e "\033[1;31m[ERROR]\033[0m $*"; }

load_state() {
    if [[ -f "${STATE_FILE}" ]]; then
        # shellcheck disable=SC1090
        source "${STATE_FILE}"
    else
        ACTIVE_SLOT="blue"
        CURRENT_TAG="latest"
        PREVIOUS_SLOT=""
        PREVIOUS_TAG=""
    fi
}

save_state() {
    cat <<EOF > "${STATE_FILE}"
ACTIVE_SLOT="${ACTIVE_SLOT}"
CURRENT_TAG="${CURRENT_TAG}"
PREVIOUS_SLOT="${PREVIOUS_SLOT}"
PREVIOUS_TAG="${PREVIOUS_TAG}"
DEPLOYED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
EOF
}

detect_active_slot() {
    if [[ -f "${UPSTREAM_CONF}" ]] && grep -q "server-green:8080" "${UPSTREAM_CONF}"; then
        echo "green"
    else
        echo "blue"
    fi
}

update_nginx_upstream() {
    local target_slot="$1"
    mkdir -p "$(dirname "${UPSTREAM_CONF}")"
    cat <<EOF > "${UPSTREAM_CONF}"
# Dynamic upstream configuration managed by scripts/deploy.sh
upstream zentrix_backend {
    server server-${target_slot}:8080 max_fails=3 fail_timeout=10s;
    server host.docker.internal:8080 backup;
    keepalive 32;
}
EOF
}

ensure_upstream_conf() {
    if [[ ! -f "${UPSTREAM_CONF}" ]]; then
        log_warn "Upstream config '${UPSTREAM_CONF}' not found; initializing default blue slot."
        update_nginx_upstream "blue"
    fi
}

cleanup_repo_images() {
    local repo="$1"
    local keep_count=3
    local kept=0
    docker images "${repo}" --format "{{.CreatedAt}}\t{{.Repository}}:{{.Tag}}" \
        | sort -r \
        | cut -f2 \
        | while read -r img; do
            local tag="${img##*:}"
            if [[ -z "${tag}" || "${tag}" == "<none>" || "${tag}" == "latest" || "${tag}" == stag-* || "${tag}" == "${CURRENT_TAG}" || "${tag}" == "${PREVIOUS_TAG}" ]]; then
                continue
            fi
            kept=$((kept + 1))
            if (( kept > keep_count )); then
                log_info "Removing old image release: ${img}"
                docker rmi "${img}" 2>/dev/null || true
            fi
        done
}

cleanup_old_images() {
    log_info "Pruning older production releases (keeping active, rollback, and last 3)..."
    cleanup_repo_images "${IMAGE_BASE}"
    cleanup_repo_images "${MIGRATE_IMAGE_BASE}"
}

# ------------------------------------------------------------------------------
# Subcommands
# ------------------------------------------------------------------------------
cmd_status() {
    load_state
    local current_active
    current_active="$(detect_active_slot)"

    echo "=========================================================="
    echo " Zentrix Blue/Green Deployment Status"
    echo "=========================================================="
    echo "  Active Slot:    ${current_active^^} (detected in Nginx upstream)"
    echo "  Active Version: ${CURRENT_TAG}"
    echo "  Previous Slot:  ${PREVIOUS_SLOT:-none}"
    echo "  Previous Tag:   ${PREVIOUS_TAG:-none}"
    echo "----------------------------------------------------------"
    echo "  Container Status:"
    docker ps --filter "name=zentrix-server" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"
    echo "----------------------------------------------------------"
    echo "  Healthcheck Probes:"
    printf "  - Blue (:8081):  "
    curl -s -m 2 http://127.0.0.1:${PORT_BLUE}/health || echo "DOWN / UNREACHABLE"
    echo ""
    printf "  - Green (:8082): "
    curl -s -m 2 http://127.0.0.1:${PORT_GREEN}/health || echo "DOWN / UNREACHABLE"
    echo ""
    echo "=========================================================="
}

cmd_deploy() {
    local tag="${1:-}"
    if [[ -z "${tag}" ]]; then
        log_error "Usage: $0 deploy <IMAGE_TAG>"
        exit 1
    fi

    load_state
    ensure_upstream_conf
    local current_active
    current_active="$(detect_active_slot)"

    local target_slot target_port old_slot
    if [[ "${current_active}" == "blue" ]]; then
        target_slot="green"
        target_port="${PORT_GREEN}"
        old_slot="blue"
    else
        target_slot="blue"
        target_port="${PORT_BLUE}"
        old_slot="green"
    fi

    local target_image="${IMAGE_BASE}:${tag}"
    local migrate_image="${MIGRATE_IMAGE_BASE}:${tag}"
    log_info "Starting zero-downtime deployment:"
    log_info "  - Active Slot:    ${current_active} (${CURRENT_TAG})"
    log_info "  - Target Slot:    ${target_slot} (Port: ${target_port})"
    log_info "  - Deploy Image:   ${target_image}"
    log_info "  - Migrate Image:  ${migrate_image}"

    # 1. Pull new Docker images
    log_info "Pulling images ${target_image} and ${migrate_image}..."
    docker pull "${target_image}"
    docker pull "${migrate_image}"

    # 2. Ensure core infra & run database migrations (fail-fast)
    log_info "Ensuring Postgres and Redis are running..."
    docker compose up -d postgres redis

    log_info "Running database migrations with ${migrate_image}..."
    MIGRATE_IMAGE="${migrate_image}" docker compose run --rm migrate

    # 3. Start target slot
    log_info "Launching container 'server-${target_slot}'..."
    if [[ "${target_slot}" == "blue" ]]; then
        SERVER_IMAGE_BLUE="${target_image}" docker compose up -d --no-deps "server-${target_slot}"
    else
        SERVER_IMAGE_GREEN="${target_image}" docker compose up -d --no-deps "server-${target_slot}"
    fi

    # 4. Healthcheck verification loop (up to 15 attempts = 30s)
    log_info "Verifying healthcheck on http://127.0.0.1:${target_port}/health..."
    local healthy=false
    for attempt in {1..15}; do
        if curl -sf -m 2 "http://127.0.0.1:${target_port}/health" >/dev/null 2>&1; then
            healthy=true
            break
        fi
        echo "  [Attempt ${attempt}/15] Server warming up... waiting 2s"
        sleep 2
    done

    # 5. Handle Healthcheck outcome
    if [[ "${healthy}" != "true" ]]; then
        log_error "Healthcheck FAILED on target slot '${target_slot}'!"
        log_warn "Aborting deployment. Stopping failed slot container..."
        docker compose stop "server-${target_slot}" || true
        log_succ "Rollback safety verified: Slot '${old_slot}' remains active with 100% traffic."
        exit 1
    fi

    log_succ "Healthcheck PASSED on target slot '${target_slot}' (HTTP 200 OK)."

    # 6. Switch Nginx Upstream & Reload
    log_info "Switching Nginx Upstream to 'server-${target_slot}:8080'..."
    update_nginx_upstream "${target_slot}"

    log_info "Ensuring Nginx ingress is running and reloading configuration..."
    docker compose up -d --no-deps ingress
    docker compose exec -T ingress nginx -s reload

    # 7. Grace period & Standby old slot
    log_info "Waiting 5 seconds for existing connections on '${old_slot}' to complete..."
    sleep 5
    log_info "Stopping previous slot 'server-${old_slot}'..."
    docker compose stop "server-${old_slot}" || true

    # 8. Persist deploy state
    PREVIOUS_SLOT="${old_slot}"
    PREVIOUS_TAG="${CURRENT_TAG}"
    ACTIVE_SLOT="${target_slot}"
    CURRENT_TAG="${tag}"
    save_state

    # 9. Clean up older images (keep last 3)
    cleanup_old_images

    log_succ "Deployment successfully completed! Version '${tag}' is now LIVE on slot '${target_slot}'."
}

cmd_rollback() {
    load_state
    if [[ -z "${PREVIOUS_TAG}" ]] || [[ -z "${PREVIOUS_SLOT}" ]]; then
        log_error "No previous deployment recorded in ${STATE_FILE} for rollback."
        exit 1
    fi

    log_warn "=========================================================="
    log_warn " INITIATING MANUAL ROLLBACK"
    log_warn " Reverting from ${ACTIVE_SLOT} (${CURRENT_TAG}) to ${PREVIOUS_SLOT} (${PREVIOUS_TAG})"
    log_warn "=========================================================="

    # Direct deployment of previous tag
    cmd_deploy "${PREVIOUS_TAG}"
}

# ------------------------------------------------------------------------------
# Entrypoint Router
# ------------------------------------------------------------------------------
case "${1:-}" in
    deploy)
        shift
        cmd_deploy "$@"
        ;;
    rollback)
        cmd_rollback
        ;;
    status)
        cmd_status
        ;;
    *)
        echo "Usage: $0 {deploy <TAG> | rollback | status}"
        exit 1
        ;;
esac

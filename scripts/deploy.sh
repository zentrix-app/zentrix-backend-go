#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Zero-Downtime Blue/Green Deployment & Rollback Script
# ==============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-zentrix-prod}"
export COMPOSE_FILE="docker-compose.yml:docker-compose.production.yml"

IMAGE_BASE="${IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-server}"
MIGRATE_IMAGE_BASE="${MIGRATE_IMAGE_BASE:-ghcr.io/zentrix-app/zentrix-migrate}"
UPSTREAM_CONF="infra/nginx/conf.d/upstream.conf"
PROM_TARGETS_FILE="monitoring/prometheus/targets/server.json"
BACKUP_DIR="backups"
STATE_FILE=".deploy_state"

PORT_BLUE=8081
PORT_GREEN=8082
PORT_INGRESS=8000

# ------------------------------------------------------------------------------
# Helper Functions
# ------------------------------------------------------------------------------
log_info()  { echo -e "\033[1;34m[INFO]\033[0m $*"; }
log_succ()  { echo -e "\033[1;32m[SUCCESS]\033[0m $*"; }
log_warn()  { echo -e "\033[1;33m[WARN]\033[0m $*"; }
log_error() { echo -e "\033[1;31m[ERROR]\033[0m $*"; }

load_env_file() {
    if [[ -f ".env" ]]; then
        set -a
        # shellcheck disable=SC1091
        source ".env"
        set +a
    fi
}

validate_prod_env() {
    local errors=()
    local foundry_key="ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80"

    if [[ ! -f ".env" ]]; then
        errors+=(".env file is missing in ${ROOT_DIR}")
    fi
    if [[ ! -s ".keys/jwt_private.pem" || ! -s ".keys/jwt_public.pem" ]]; then
        errors+=("JWT RSA key pair missing or empty in .keys/ (jwt_private.pem, jwt_public.pem)")
    else
        local key_perm
        key_perm="$(stat -c '%a' .keys/jwt_private.pem 2>/dev/null || echo "")"
        if [[ -n "${key_perm}" && "${key_perm: -1}" =~ [4567] ]]; then
            errors+=(".keys/jwt_private.pem is world-readable (mode ${key_perm}); restrict to 600 or 640")
        fi
    fi
    if [[ "${APP_ENV:-}" != "production" ]]; then
        errors+=("APP_ENV must be 'production' (got '${APP_ENV:-unset}')")
    fi
    if [[ -z "${DB_PASSWORD:-}" || "${DB_PASSWORD}" == "admin123" ]]; then
        errors+=("DB_PASSWORD must be set and not default 'admin123'")
    fi
    if [[ -z "${REDIS_PASSWORD:-}" || "${REDIS_PASSWORD}" == "redispass" ]]; then
        errors+=("REDIS_PASSWORD must be set and not default 'redispass'")
    fi
    if [[ -z "${DATA_ENCRYPTION_KEY:-}" || "${DATA_ENCRYPTION_KEY}" == replace-with-* ]]; then
        errors+=("DATA_ENCRYPTION_KEY must be set to a valid 32-byte base64 key")
    fi
    if [[ "${ALLOW_PREPROD_MOCK:-false}" == "true" ]]; then
        log_warn "ALLOW_PREPROD_MOCK=true: skipping BSC Mainnet & SMTP strict checks (pre-production mode)."
        if [[ -n "${TELEGRAM_ADMIN_CHAT_ID:-}" && ! "${TELEGRAM_ADMIN_CHAT_ID}" =~ ^-?[0-9]+$ ]]; then
            errors+=("TELEGRAM_ADMIN_CHAT_ID must be a numeric Telegram chat ID")
        fi
    else
        if [[ "${CHAIN_MODE:-}" != "bsc" ]]; then
            errors+=("CHAIN_MODE must be 'bsc' for production (got '${CHAIN_MODE:-unset}')")
        fi
        if [[ "${CHAIN_ID:-}" != "56" ]]; then
            errors+=("CHAIN_ID must be '56' for BSC Mainnet (got '${CHAIN_ID:-unset}')")
        fi
        if [[ -z "${BSC_RPC_URL:-}" || "${BSC_RPC_URL}" =~ (anvil|localhost|127\.0\.0\.1) ]]; then
            errors+=("BSC_RPC_URL must point to a real BSC Mainnet RPC endpoint (got '${BSC_RPC_URL:-unset}')")
        fi
        local normalized_pk="${HOT_WALLET_PRIVATE_KEY:-}"
        normalized_pk="${normalized_pk#0x}"
        if [[ -z "${normalized_pk}" || "${normalized_pk,,}" == "${foundry_key}" ]]; then
            errors+=("HOT_WALLET_PRIVATE_KEY must be set to the production hot wallet key (not empty or Foundry test key)")
        fi
        if [[ -z "${USDT_CONTRACT_ADDRESS:-}" || -z "${VAULT_CONTRACT_ADDRESS:-}" ]]; then
            errors+=("USDT_CONTRACT_ADDRESS and VAULT_CONTRACT_ADDRESS must be set")
        fi
        if [[ "${EMAIL_PROVIDER:-}" != "smtp" || -z "${SMTP_HOST:-}" || -z "${SMTP_USER:-}" ]]; then
            errors+=("EMAIL_PROVIDER=smtp with SMTP_HOST and SMTP_USER is required in production")
        fi
        local has_webhook=false
        # ALERT_WEBHOOK_URL does not count: Alertmanager has no receiver for it and would drop every alert.
        if [[ -n "${ALERT_DISCORD_WEBHOOK_URL:-}" ]]; then
            has_webhook=true
        fi
        local has_telegram=false
        if [[ -n "${TELEGRAM_BOT_TOKEN:-}" && -n "${TELEGRAM_ADMIN_CHAT_ID:-}" ]]; then
            if [[ ! "${TELEGRAM_ADMIN_CHAT_ID}" =~ ^-?[0-9]+$ ]]; then
                errors+=("TELEGRAM_ADMIN_CHAT_ID must be a numeric Telegram chat ID")
            else
                has_telegram=true
            fi
        fi
        if [[ "${has_webhook}" == "false" && "${has_telegram}" == "false" ]]; then
            errors+=("Alertmanager needs an alert channel in production (ALERT_DISCORD_WEBHOOK_URL, or TELEGRAM_BOT_TOKEN + TELEGRAM_ADMIN_CHAT_ID)")
        fi
    fi
    if [[ -z "${ALERT_DEADMAN_URL:-}" ]]; then
        log_warn "ALERT_DEADMAN_URL is not set: nobody is told when this host or Alertmanager itself goes down."
    fi
    if [[ -z "${TENANT_ID:-}" || -z "${BROKER_CODE:-}" ]]; then
        errors+=("TENANT_ID and BROKER_CODE must be set for production tenant bootstrap")
    elif [[ "${BROKER_CODE,,}" == "sim" && "${ALLOW_SIM_BROKER:-false}" != "true" ]]; then
        errors+=("BROKER_CODE cannot be 'sim' in production unless ALLOW_SIM_BROKER=true is explicitly set")
    fi
    if [[ -z "${CORS_ALLOWED_ORIGINS:-}" || "${CORS_ALLOWED_ORIGINS}" =~ (localhost|127\.0\.0\.1) ]]; then
        errors+=("CORS_ALLOWED_ORIGINS must specify production frontend origins (no localhost/127.0.0.1)")
    fi
    if [[ -z "${AUTH_SSO_REDIRECT_URIS:-}" || "${AUTH_SSO_REDIRECT_URIS}" =~ (localhost|127\.0\.0\.1) ]]; then
        errors+=("AUTH_SSO_REDIRECT_URIS must specify production SSO callback URIs (no localhost/127.0.0.1)")
    fi

    if (( ${#errors[@]} > 0 )); then
        log_error "Production pre-flight validation failed:"
        for err in "${errors[@]}"; do
            echo "  - ${err}" >&2
        done
        exit 1
    fi
    log_succ "Production environment pre-flight validation passed (BSC Mainnet, secrets, SMTP, Alerts)."
}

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

update_prometheus_target() {
    local target_slot="$1"
    mkdir -p "$(dirname "${PROM_TARGETS_FILE}")"
    cat <<EOF > "${PROM_TARGETS_FILE}"
[
  {
    "targets": ["server-${target_slot}:8080"],
    "labels": {
      "service": "zentrix-server",
      "slot": "${target_slot}",
      "env": "production"
    }
  }
]
EOF
}

ensure_prometheus_target() {
    if [[ ! -f "${PROM_TARGETS_FILE}" ]]; then
        update_prometheus_target "$(detect_active_slot)"
    fi
}

TEXTFILE_DIR="monitoring/textfile_collector"

send_ops_alert() {
    local text="$1"
    local sent=false
    local webhook_url="${ALERT_DISCORD_WEBHOOK_URL:-${ALERT_WEBHOOK_URL:-}}"

    if [[ -n "${webhook_url}" ]]; then
        local plain_text
        plain_text="${text//<b>/**}"
        plain_text="${plain_text//<\/b>/**}"
        local escaped
        escaped="${plain_text//\\/\\\\}"
        escaped="${escaped//\"/\\\"}"
        escaped="${escaped//$'\n'/\\n}"
        if curl -fsS --max-time 10 \
            -H "Content-Type: application/json" \
            -X POST "${webhook_url}" \
            -d "{\"content\":\"${escaped}\"}" >/dev/null 2>&1; then
            sent=true
        else
            log_warn "Failed to send webhook alert."
        fi
    fi

    if [[ -n "${TELEGRAM_BOT_TOKEN:-}" && -n "${TELEGRAM_ADMIN_CHAT_ID:-}" ]]; then
        local thread_args=()
        if [[ -n "${TELEGRAM_THREAD_ID:-}" ]]; then
            thread_args=(-d "message_thread_id=${TELEGRAM_THREAD_ID}")
        fi
        if curl -fsS --max-time 10 \
            -X POST "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/sendMessage" \
            -d "chat_id=${TELEGRAM_ADMIN_CHAT_ID}" \
            "${thread_args[@]}" \
            -d "parse_mode=HTML" \
            --data-urlencode "text=${text}" >/dev/null 2>&1; then
            sent=true
        elif [[ "${sent}" == "false" ]]; then
            log_warn "Failed to send Telegram alert."
        fi
    fi
}

write_backup_metrics() {
    local exit_code="$1"
    local size_bytes="${2:-0}"
    local now_ts
    now_ts="$(date -u +%s)"
    mkdir -p "${TEXTFILE_DIR}"
    chmod 755 "${TEXTFILE_DIR}"
    local metrics_file="${TEXTFILE_DIR}/zentrix_backup.prom"
    local tmp_file="${metrics_file}.tmp.$$"

    local last_success_ts=0
    if [[ "${exit_code}" -eq 0 ]]; then
        last_success_ts="${now_ts}"
    elif [[ -f "${metrics_file}" ]]; then
        last_success_ts="$(awk '/^zentrix_backup_last_success_timestamp_seconds / {print $2}' "${metrics_file}" 2>/dev/null | head -n1)"
        last_success_ts="${last_success_ts:-0}"
    fi

    cat <<EOF > "${tmp_file}"
# HELP zentrix_backup_last_exit_code Exit code of the most recent PostgreSQL backup (0 = success).
# TYPE zentrix_backup_last_exit_code gauge
zentrix_backup_last_exit_code ${exit_code}
# HELP zentrix_backup_last_run_timestamp_seconds Unix timestamp of the most recent backup attempt.
# TYPE zentrix_backup_last_run_timestamp_seconds gauge
zentrix_backup_last_run_timestamp_seconds ${now_ts}
# HELP zentrix_backup_last_success_timestamp_seconds Unix timestamp of the most recent verified PostgreSQL backup.
# TYPE zentrix_backup_last_success_timestamp_seconds gauge
zentrix_backup_last_success_timestamp_seconds ${last_success_ts}
# HELP zentrix_backup_last_size_bytes Size in bytes of the most recent verified PostgreSQL backup dump.
# TYPE zentrix_backup_last_size_bytes gauge
zentrix_backup_last_size_bytes ${size_bytes}
EOF
    chmod 644 "${tmp_file}"
    mv -f "${tmp_file}" "${metrics_file}"
}

write_offsite_metrics() {
    local exit_code="$1"
    local metrics_file="${TEXTFILE_DIR}/zentrix_backup_offsite.prom"
    local tmp_file="${metrics_file}.tmp.$$"
    local last_success_ts=0
    if [[ "${exit_code}" -eq 0 ]]; then
        last_success_ts="$(date -u +%s)"
    elif [[ -f "${metrics_file}" ]]; then
        last_success_ts="$(awk '/^zentrix_backup_offsite_last_success_timestamp_seconds / {print $2}' "${metrics_file}")"
    fi
    cat <<EOF > "${tmp_file}"
# HELP zentrix_backup_offsite_last_success_timestamp_seconds Unix timestamp of the most recent backup uploaded off the server.
# TYPE zentrix_backup_offsite_last_success_timestamp_seconds gauge
zentrix_backup_offsite_last_success_timestamp_seconds ${last_success_ts:-0}
EOF
    chmod 644 "${tmp_file}"
    mv -f "${tmp_file}" "${metrics_file}"
}

# The local dump is already verified, so a failed upload alerts but never blocks a deploy.
upload_backup_offsite() {
    local dump_file="$1"
    if [[ -z "${BACKUP_R2_BUCKET:-}" ]]; then
        log_warn "BACKUP_R2_BUCKET is not set: this backup exists only on this server."
        return 0
    fi
    if "${SCRIPT_DIR}/backup-offsite.sh" "${dump_file}"; then
        write_offsite_metrics 0
        log_succ "Encrypted backup uploaded to R2 bucket '${BACKUP_R2_BUCKET}'."
    else
        write_offsite_metrics 1
        send_ops_alert $'🔴 <b>OFFSITE BACKUP FAILED</b>\n<b>Env:</b> production\n<b>File:</b> '"$(basename "${dump_file}")"$'\n<b>Reason:</b> encryption or R2 upload failed; the local dump is fine'
        log_warn "Offsite backup failed; the local dump is kept."
    fi
}

backup_database() {
    local prefix="${1:-manual}"
    local db_user="${DB_USER:-admin}"
    local db_name="${DB_NAME:-zentrix}"
    mkdir -p "${BACKUP_DIR}"
    local dump_file="${BACKUP_DIR}/${prefix}_${db_name}_$(date -u +"%Y%m%dT%H%M%SZ").dump"

    log_info "Ensuring Postgres is healthy before creating backup..."
    if ! docker compose up -d postgres; then
        write_backup_metrics 1 0
        send_ops_alert $'🔴 <b>BACKUP FAILED</b>\n<b>Env:</b> production\n<b>Prefix:</b> '"${prefix}"$'\n<b>Reason:</b> docker compose up -d postgres failed'
        log_error "Failed to ensure Postgres container is running."
        exit 1
    fi
    local pg_ready=0
    for attempt in {1..15}; do
        if docker compose exec -T postgres pg_isready -U "${db_user}" -d "${db_name}" >/dev/null 2>&1; then
            pg_ready=1
            break
        fi
        sleep 2
    done
    if [[ "${pg_ready}" -ne 1 ]]; then
        write_backup_metrics 1 0
        send_ops_alert $'🔴 <b>BACKUP FAILED</b>\n<b>Env:</b> production\n<b>Prefix:</b> '"${prefix}"$'\n<b>Reason:</b> PostgreSQL did not become ready in time'
        log_error "PostgreSQL did not become ready for backup."
        exit 1
    fi

    log_info "Creating PostgreSQL backup at '${dump_file}'..."
    if ! docker compose exec -T postgres pg_dump -U "${db_user}" -d "${db_name}" --format=custom --no-owner > "${dump_file}" || [[ ! -s "${dump_file}" ]]; then
        rm -f "${dump_file}"
        write_backup_metrics 1 0
        send_ops_alert $'🔴 <b>BACKUP FAILED</b>\n<b>Env:</b> production\n<b>Prefix:</b> '"${prefix}"$'\n<b>Reason:</b> pg_dump failed or output file is empty'
        log_error "PostgreSQL backup failed; aborting to protect production data."
        exit 1
    fi
    if ! docker compose exec -T postgres pg_restore --list < "${dump_file}" >/dev/null 2>&1; then
        rm -f "${dump_file}"
        write_backup_metrics 1 0
        send_ops_alert $'🔴 <b>BACKUP FAILED</b>\n<b>Env:</b> production\n<b>Prefix:</b> '"${prefix}"$'\n<b>Reason:</b> pg_restore --list verification failed'
        log_error "PostgreSQL backup verification (pg_restore --list) failed; aborting."
        exit 1
    fi
    local size_bytes
    size_bytes="$(stat -c %s "${dump_file}" 2>/dev/null || wc -c < "${dump_file}")"
    write_backup_metrics 0 "${size_bytes}"
    log_succ "PostgreSQL backup saved & verified: ${dump_file} ($(du -h "${dump_file}" | cut -f1))."

    # Retain the 10 most recent dumps of each kind, so a day with many deploys does not push out the daily ones
    mapfile -t old_dumps < <(ls -1t "${BACKUP_DIR}/${prefix}"_*.dump 2>/dev/null | tail -n +11)
    if (( ${#old_dumps[@]} > 0 )); then
        rm -f "${old_dumps[@]}"
        log_info "Pruned ${#old_dumps[@]} old '${prefix}' backup dump(s) (keeping latest 10)."
    fi

    upload_backup_offsite "${dump_file}"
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

# A deploy replaces config files, but a container keeps the file it mounted at start: a reload reads the old content again.
has_stale_mounts() {
    local container="$1" src dst
    while IFS='|' read -r src dst; do
        [[ -f "${src}" ]] || continue
        docker exec "${container}" cat "${dst}" 2>/dev/null | cmp -s - "${src}" || return 0
    done < <(docker inspect --format '{{range .Mounts}}{{if eq .Type "bind"}}{{.Source}}|{{.Destination}}{{println}}{{end}}{{end}}' "${container}")
    return 1
}

OBSERVABILITY_ENV="monitoring/.env.observability"

# -p: the COMPOSE_PROJECT_NAME exported above would override the name in the file and start over with empty volumes.
observability_compose() {
    docker compose -p zentrix-observability --env-file "${OBSERVABILITY_ENV}" -f monitoring/docker-compose.observability.yml "$@"
}

container_network() {
    docker inspect --format '{{range $name, $_ := .NetworkSettings.Networks}}{{println $name}}{{end}}' "$1" 2>/dev/null | head -n1
}

# Starts or updates Grafana, Loki, Alloy and the host exporters. Returns 1 when something needs attention.
deploy_observability() {
    if [[ ! -f "${OBSERVABILITY_ENV}" ]]; then
        log_warn "${OBSERVABILITY_ENV} not found: observability stack skipped, see monitoring/README.md."
        return 1
    fi
    # The stack must join the networks its targets really use, whatever their compose project is called.
    local prod_net staging_net
    prod_net="$(container_network zentrix-prometheus)"
    staging_net="$(container_network zentrix-server-staging)"
    [[ -z "${prod_net}" ]] || export PROD_DOCKER_NETWORK="${prod_net}"
    [[ -z "${staging_net}" ]] || export STAGING_DOCKER_NETWORK="${staging_net}"

    log_info "Updating the observability stack..."
    observability_compose up -d --remove-orphans || return 1
    local service
    for service in blackbox-exporter loki alloy; do
        if has_stale_mounts "zentrix-${service}"; then
            log_info "Configuration of ${service} changed; restarting it..."
            observability_compose restart "${service}" || return 1
        fi
    done
    # Its directories are always current, but data sources are only read at startup.
    observability_compose restart grafana || return 1

    # Only restarts during this pause count: a container may have restarted once long ago.
    local failed=0 id name state restarts
    local -A restarts_before=()
    for id in $(observability_compose ps -aq); do
        restarts_before["${id}"]="$(docker inspect --format '{{.RestartCount}}' "${id}")"
    done
    sleep "${OBSERVABILITY_SETTLE_SECONDS:-10}"
    for id in "${!restarts_before[@]}"; do
        read -r name state restarts < <(docker inspect --format '{{.Name}} {{.State.Status}} {{.RestartCount}}' "${id}")
        if [[ "${state}" != "running" || "${restarts}" != "${restarts_before[${id}]}" ]]; then
            log_warn "${name#/} is not stable (${state}); check: docker logs ${name#/}"
            failed=1
        fi
    done
    # GRAFANA_ADMIN_PASSWORD only applies to a new volume, so an old one may still have the former default.
    if docker exec zentrix-grafana curl -sf -m 5 -u admin:changeme http://127.0.0.1:3000/api/org >/dev/null 2>&1; then
        log_warn "Grafana still accepts the default password 'changeme'. Reset it now, see monitoring/README.md."
        failed=1
    fi
    [[ "${failed}" -eq 0 ]] || return 1
    log_succ "Observability stack is up to date."
}

# A server older than migration 000059 ignores the platform fee: trades would go uncharged and recalls would fail.
require_platform_fee_support() {
    local migrate_image="$1" has_table rates
    if docker run --rm --entrypoint grep "${migrate_image}" -q "000059_platform_fee" /app/migrate; then
        return 0
    fi
    docker compose up -d --wait postgres
    fee_sql() { docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U "${DB_USER:-admin}" -d "${DB_NAME:-zentrix}" -tAc "$1" </dev/null; }
    has_table="$(fee_sql "SELECT to_regclass('platform_fee_rates') IS NOT NULL")" || exit 1
    [[ "${has_table}" == "f" ]] && return 0
    rates="$(fee_sql "SELECT COUNT(*) FROM platform_fee_rates")" || exit 1
    if [[ "${rates}" != "0" ]]; then
        log_error "This version does not know the platform fee, and fees are already set. Deploy a newer version instead."
        exit 1
    fi
}

cmd_deploy() {
    local tag="${1:-}"
    if [[ -z "${tag}" ]]; then
        log_error "Usage: $0 deploy <IMAGE_TAG>"
        exit 1
    fi

    load_env_file
    validate_prod_env
    load_state
    ensure_upstream_conf
    ensure_prometheus_target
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
    require_platform_fee_support "${migrate_image}"

    # 2. Ensure core infra, take pre-migrate DB backup, and run database migrations (fail-fast)
    log_info "Ensuring Postgres and Redis are running..."
    docker compose up -d postgres redis

    backup_database "pre_migrate"

    log_info "Running database migrations with ${migrate_image}..."
    MIGRATE_IMAGE="${migrate_image}" docker compose run --rm migrate
    ./scripts/postgres/apply-roles.sh zentrix-postgres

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

    # 6. Switch Nginx Upstream & Reload (with automatic revert on probe failure)
    log_info "Switching Nginx Upstream to 'server-${target_slot}:8080'..."
    update_nginx_upstream "${target_slot}"

    revert_upstream() {
        log_warn "Reverting Nginx upstream back to '${old_slot}'..."
        update_nginx_upstream "${old_slot}"
        docker compose exec -T ingress nginx -s reload || true
        docker compose stop "server-${target_slot}" || true
    }

    log_info "Ensuring Nginx ingress is running and reloading configuration..."
    docker compose up -d --no-deps ingress
    if has_stale_mounts zentrix-ingress; then
        log_info "nginx.conf changed; validating it, then restarting the ingress..."
        if ! docker compose run --rm --no-deps -T ingress nginx -t </dev/null; then
            log_error "New nginx.conf is invalid; the ingress keeps running the previous one."
            revert_upstream
            exit 1
        fi
        docker compose restart ingress
    else
        docker compose exec -T ingress nginx -s reload
    fi

    # Retries cover the moment a restarted ingress is not listening yet
    if ! curl -sf -m 3 --retry 5 --retry-delay 1 --retry-all-errors "http://127.0.0.1:${PORT_INGRESS}/health" >/dev/null 2>&1; then
        log_error "Ingress healthcheck failed on http://127.0.0.1:${PORT_INGRESS}/health after reload!"
        revert_upstream
        exit 1
    fi
    local metrics_code
    metrics_code="$(curl -s -o /dev/null -w "%{http_code}" -m 3 "http://127.0.0.1:${PORT_INGRESS}/metrics" || echo "000")"
    if [[ "${metrics_code}" != "403" ]]; then
        log_error "Security check failed: public /metrics via ingress returned HTTP ${metrics_code} (expected 403)!"
        revert_upstream
        exit 1
    fi
    log_succ "Ingress verified on :${PORT_INGRESS} (/health=200, /metrics=403)."

    if [[ -n "${CLOUDFLARE_TUNNEL_TOKEN:-}" ]] || grep -qE '^CLOUDFLARE_TUNNEL_TOKEN=[^[:space:]#]+' .env 2>/dev/null; then
        log_info "Ensuring Cloudflare Tunnel (cloudflared) is running..."
        docker compose --profile tunnel up -d --no-deps cloudflared
    fi

    # 7. Grace period & Standby old slot
    local drain_seconds="${DEPLOY_DRAIN_SECONDS:-15}"
    log_info "Waiting ${drain_seconds}s for existing connections on '${old_slot}' to complete..."
    sleep "${drain_seconds}"
    log_info "Stopping previous slot 'server-${old_slot}'..."
    docker compose stop "server-${old_slot}" || true

    # 8. Update Prometheus active target & ensure monitoring stack is up/reloaded
    update_prometheus_target "${target_slot}"
    docker compose up -d --no-deps postgres-exporter redis-exporter prometheus alertmanager
    # The new version is already live, so a monitoring problem must not fail the deploy
    if has_stale_mounts zentrix-prometheus; then
        log_info "Prometheus configuration changed; validating it, then restarting Prometheus..."
        if docker compose run --rm --no-deps -T --entrypoint promtool prometheus check config /etc/prometheus/prometheus.yml </dev/null; then
            docker compose restart prometheus || log_warn "Prometheus restart failed."
        else
            log_warn "New Prometheus configuration is invalid; Prometheus keeps running the previous one."
        fi
    else
        docker compose kill -s SIGHUP prometheus 2>/dev/null || true
    fi
    if has_stale_mounts zentrix-alertmanager; then
        log_info "Alertmanager configuration changed; restarting Alertmanager..."
        docker compose restart alertmanager || log_warn "Alertmanager restart failed."
    fi
    deploy_observability || log_warn "Observability stack needs attention; the deployment itself goes on."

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
    observability)
        deploy_observability
        ;;
    backup)
        load_env_file
        backup_database "scheduled"
        ;;
    *)
        echo "Usage: $0 {deploy <TAG> | rollback | status | observability | backup}"
        exit 1
        ;;
esac

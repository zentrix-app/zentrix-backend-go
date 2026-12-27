#!/usr/bin/env bash
# Validates the monitoring config with the image versions of docker-compose.yml and runs the alert rule tests.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

compose_image() { sed -n "s|^ *image: \(.*/$1:.*\)|\1|p" docker-compose.yml monitoring/docker-compose.observability.yml; }
PROMETHEUS_IMAGE="$(compose_image prometheus)"
ALERTMANAGER_IMAGE="$(compose_image alertmanager)"

echo "==> Monitoring files mounted by a container are copied by the production deploy"
SOURCES=",$(sed -n 's/^ *source: "\(.*\)"$/\1/p' .github/workflows/deploy-production.yml),"
missing=0
while read -r path; do
    # The server writes these two itself
    case "${path}" in monitoring/prometheus/targets | monitoring/textfile_collector) continue ;; esac
    parent="${path}"
    until [[ "${SOURCES}" == *",${parent},"* ]]; do
        if [[ "${parent}" == "." ]]; then
            echo "ERROR: ${path} is mounted but not in the source list of deploy-production.yml" >&2
            missing=1
            break
        fi
        parent="$(dirname "${parent}")"
    done
done < <(
    sed -n 's|^ *- \./\(monitoring/[^:]*\):.*|\1|p' docker-compose.yml
    sed -n 's|^ *- \./\([^:]*\):.*|monitoring/\1|p' monitoring/docker-compose.observability.yml
)
[[ "${missing}" -eq 0 ]]

echo "==> Observability stack config"
observability_config() { docker compose -f monitoring/docker-compose.observability.yml config --quiet; }
if GRAFANA_ADMIN_PASSWORD="" observability_config 2>/dev/null; then
    echo "ERROR: Grafana would start without a password of its own" >&2
    exit 1
fi
GRAFANA_ADMIN_PASSWORD=ci observability_config
run_config() {
    local file="$1" image="$2" entrypoint="$3"
    shift 3
    docker run --rm --network none -v "${PWD}/monitoring/${file}:/config:ro" --entrypoint "${entrypoint}" "${image}" "$@"
}
run_config loki/loki-config.yml "$(compose_image loki)" /usr/bin/loki -config.file=/config -verify-config
run_config blackbox/blackbox.yml "$(compose_image blackbox-exporter)" /bin/blackbox_exporter --config.file=/config --config.check
run_config alloy/config.alloy "$(compose_image alloy)" /bin/alloy fmt /config >/dev/null
jq empty monitoring/grafana/dashboards/*.json

echo "==> Prometheus config and alert rule tests"
promtool() {
    docker run --rm --network none -v "${PWD}/monitoring/prometheus:/etc/prometheus:ro" --entrypoint promtool "${PROMETHEUS_IMAGE}" "$@"
}
promtool check config /etc/prometheus/prometheus.yml
promtool test rules /etc/prometheus/tests/alerts_test.yml

echo "==> Alertmanager templates"
for channel in discord telegram; do
    sed -e 's|__[A-Z_]*_URL__|https://example.com/hook|g' \
        -e 's|__TELEGRAM_BOT_TOKEN__|token|; s|__TELEGRAM_ADMIN_CHAT_ID__|-1001|; s|__TELEGRAM_THREAD_ID_LINE__|message_thread_id: 1|' \
        "monitoring/prometheus/alertmanager.${channel}.yml" \
        | docker run --rm -i --network none --entrypoint sh "${ALERTMANAGER_IMAGE}" -ec '
            cat > /tmp/am.yml
            amtool check-config /tmp/am.yml
            amtool config routes test --config.file=/tmp/am.yml --verify.receivers=deadman alertname=Watchdog severity=none
            amtool config routes test --config.file=/tmp/am.yml --verify.receivers='"${channel}"'-ops alertname=PostgresDown severity=critical env=production'
done

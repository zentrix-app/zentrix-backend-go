#!/usr/bin/env bash
# Validates the monitoring config with the image versions of docker-compose.yml and runs the alert rule tests.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

compose_image() { sed -n "s|^ *image: \(prom/$1:.*\)|\1|p" docker-compose.yml; }
PROMETHEUS_IMAGE="$(compose_image prometheus)"
ALERTMANAGER_IMAGE="$(compose_image alertmanager)"

echo "==> Files mounted by docker-compose.yml are copied by the production deploy"
missing=0
while read -r file; do
    if ! grep -E '^ +source: ' .github/workflows/deploy-production.yml | grep -qF "${file}"; then
        echo "ERROR: ${file} is mounted but not in the source list of deploy-production.yml" >&2
        missing=1
    fi
done < <(grep -oE '\./monitoring/[^:]+\.yml' docker-compose.yml | sed 's|^\./||' | sort -u)
[[ "${missing}" -eq 0 ]]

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

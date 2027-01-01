#!/usr/bin/env bash
# Shows how the production server placed the broker's clients in the tree. It only reads, and prints no name, email or address,
# because the log of the workflow is public.
#
#   ssh <server> 'bash -s' < scripts/inspect-tree.sh
set -euo pipefail

POSTGRES=zentrix-postgres
BROKER=zentrix-broker-sim

docker inspect -f '{{.Name}} {{.Config.Image}} {{.State.Status}}' $(docker ps -aq --filter name=zentrix-) | sed -E 's#ghcr.io/[^:]*/##' | sort

docker exec -i "$POSTGRES" sh -c 'exec psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' <<'SQL'
BEGIN READ ONLY;
\echo == clients: what the broker said, and what they are
SELECT t.code, COALESCE(bc.external_client_id, tu.external_user_uuid) AS client, bc.tier AS said, bc.parent_client_id AS said_under,
       bc.tier_pending AS pending, bc.tier_problem AS problem, tu.role, p.external_user_uuid AS under,
       u.last_login_at IS NOT NULL AS signed_in, tu.created_at::timestamp(0) AS member_since
FROM broker_clients bc
FULL JOIN tenant_users tu ON tu.tenant_id = bc.tenant_id AND tu.external_user_uuid = bc.external_client_id
JOIN tenants t ON t.id = COALESCE(bc.tenant_id, tu.tenant_id)
LEFT JOIN tenant_users p ON p.id = tu.parent_tenant_user_id
LEFT JOIN users u ON u.id = tu.user_id
ORDER BY 1, 2 LIMIT 200;
\echo == positions they had before
SELECT tu.external_user_uuid AS client, h.role, p.external_user_uuid AS under, h.effective_from::timestamp(0), h.effective_to::timestamp(0)
FROM tree_history h JOIN tenant_users tu ON tu.id = h.tenant_user_id LEFT JOIN tenant_users p ON p.id = h.parent_tenant_user_id
ORDER BY h.effective_to DESC LIMIT 50;
\echo == refused lines
SELECT source, kind, ref, status, LEFT(reason, 160) AS reason FROM ingest_failures ORDER BY created_at DESC LIMIT 30;
\echo == tree events
SELECT status, retry_count, COUNT(*), MAX(created_at)::timestamp(0) AS last FROM outbox_messages WHERE topic = 'broker.tree-events' GROUP BY 1, 2;
\echo == trades
SELECT status, type, COUNT(*) FROM transactions GROUP BY 1, 2 ORDER BY 1, 2;
\echo == current rates
SELECT p.external_user_uuid AS from_client, c.external_user_uuid AS to_client, a.rate, a.effective_from::timestamp(0)
FROM commission_agreements a JOIN tenant_users p ON p.id = a.parent_tenant_user_id LEFT JOIN tenant_users c ON c.id = a.child_tenant_user_id
WHERE a.effective_to IS NULL ORDER BY 4;
COMMIT;
SQL

echo "== webhook address changed on the broker site"
docker exec "$BROKER" sh -c "grep -qE '\"webhook_url\": *\"[^\"]' /app/data/.sim-state.json && echo yes || echo no"

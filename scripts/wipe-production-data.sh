#!/usr/bin/env bash
# Deletes every member, trade, commission, wallet and withdrawal of every broker on the production server, together with
# the clients and accounts of the broker site. It takes NO backup and cannot be undone.
#
#   ssh <server> 'bash -s'          < scripts/wipe-production-data.sh   # only counts what would go
#   ssh <server> 'bash -s -- --yes' < scripts/wipe-production-data.sh   # deletes
#
# Stays: admins and their audit log, brokers and their connections, Zentrix's fee rates, API keys, webhooks, plans,
# subscriptions, feature flags, email settings. The site is down while it runs. Nothing runs this script by itself.
set -euo pipefail

POSTGRES=zentrix-postgres
BROKER=zentrix-broker-sim
# Everything that writes to the database or talks to the broker site.
WRITERS=(zentrix-server-blue zentrix-server-green zentrix-broker-svc "$BROKER")
STATE=/app/data/.sim-state.json

die() { echo "STOPPED: $*" >&2; exit 1; }

case "${1:-}" in
  '') delete=false ;;
  --yes) delete=true ;;
  *) die "unknown argument $1; use --yes to delete, nothing to count" ;;
esac

running() { [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" = true ]; }
running "$POSTGRES" || die "$POSTGRES is not running here; is this the production server?"
# Left alone, the broker site would report its old clients and trades again.
running "$BROKER" || die "$BROKER is not running here; its data must go together with the database"

sql() { docker exec -i "$POSTGRES" sh -c 'exec psql -X -q -At -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"'; }
# Works on the broker's files whether or not it is running.
on_state() { docker run --rm --network none --volumes-from "$BROKER" --entrypoint sh "$(docker inspect -f '{{.Image}}' "$BROKER")" -c "$1" sh "$STATE"; }

# The checks, shared by the count and the deletion. A table in neither list stops both: somebody has to decide about it.
CHECKS=$(cat <<'SQL'
CREATE TEMP TABLE wipe (name text) ON COMMIT DROP;
INSERT INTO wipe SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename IN (
  'users', 'tenant_users', 'tree_history', 'broker_clients', 'trading_accounts', 'kyc_profiles', 'kyc_documents',
  'transactions', 'commission_agreements', 'commission_transactions',
  'wallet_accounts', 'wallet_ledgers', 'wallet_adjustments', 'user_wallets', 'wallet_otps',
  'withdrawals', 'auto_withdraw_configs', 'payout_transactions',
  'broker_settlements', 'broker_settlement_payments', 'broker_deposits', 'broker_statements', 'broker_statement_lines', 'statement_submissions',
  'platform_ledgers', 'platform_transfers',
  'ingest_failures', 'invoices', 'invoice_payments',
  'user_notifications', 'notification_preferences', 'support_tickets', 'support_messages', 'email_logs',
  'outbox_messages', 'partner_webhook_deliveries');
DO $$
DECLARE found text; n bigint;
BEGIN
  SELECT string_agg(tablename, ', ') INTO found FROM pg_tables WHERE schemaname = 'public'
    AND tablename NOT IN (SELECT name FROM wipe)
    AND tablename NOT IN ('admins', 'admin_audit_logs', 'admin_tenant_scopes', 'tenants', 'broker_connections', 'settlement_rules', 'broker_wallets', 'deposit_cursors', 'platform_fee_rates', 'platform_wallet', 'partner_api_keys',
      'partner_webhook_endpoints', 'plans', 'subscriptions', 'feature_flags', 'feature_flag_overrides', 'email_settings',
      'email_templates', 'schema_migrations');
  IF found IS NOT NULL THEN
    RAISE EXCEPTION 'this script does not know whether to delete: %', found;
  END IF;
  SELECT (SELECT COUNT(*) FROM withdrawals WHERE status NOT IN ('CONFIRMED', 'FAILED'))
       + (SELECT COUNT(*) FROM payout_transactions WHERE status NOT IN ('CONFIRMED', 'FAILED')) INTO n;
  IF n > 0 THEN
    RAISE EXCEPTION '% withdrawals or payouts are not finished; finish or refuse them on the admin site first', n;
  END IF;
END $$;
SQL
)

echo "Database rows to delete:"
sql <<SQL
BEGIN;
$CHECKS
SELECT '  ' || name || ': ' || (xpath('/row/n/text()', query_to_xml(format('SELECT COUNT(*) AS n FROM %I', name), true, true, '')))[1]
FROM wipe ORDER BY name;
ROLLBACK;
SQL
echo "Broker site:"
# json.MarshalIndent writes the fields of the state itself with two spaces and a client's key with four.
check_state='
  [ -f "$1" ] || { echo "no state file $1" >&2; exit 1; }
  grep -qE "^  \"next_ticket\": [0-9]+" "$1" && grep -qE "^  \"next_account\": [0-9]+" "$1" || { echo "cannot read $1" >&2; exit 1; }
  ! grep -q "\"status\": \"PENDING\"" "$1" || { echo "a rebate payout of the broker site is not finished" >&2; exit 1; }
'
on_state "$check_state"'
  echo "  clients: $(grep -cE "^      \"email\": " "$1" || true), with all their accounts, trades and sign-ins"
' || die "the broker site cannot be wiped now; nothing was deleted"

if ! $delete; then
  echo "Nothing was deleted. Run again with --yes to delete all of this, without a backup."
  exit 0
fi

stopped=()
restart() {
  local code=$?
  [ ${#stopped[@]} -eq 0 ] || docker start "${stopped[@]}" >/dev/null || code=1
  [ "$code" -eq 0 ] || echo "FAILED: see the message above. Running it again is safe." >&2
  exit "$code"
}
trap restart EXIT
for container in "${WRITERS[@]}"; do
  if running "$container"; then
    stopped+=("$container")
    docker stop "$container" >/dev/null
  fi
done

# Checked again now that nothing writes any more. TRUNCATE without CASCADE refuses to reach a table that has to stay.
sql <<SQL
BEGIN;
SET LOCAL lock_timeout = '30s';
$CHECKS
DO \$\$ BEGIN EXECUTE (SELECT 'TRUNCATE ' || string_agg(format('%I', name), ', ') FROM wipe); END \$\$;
-- The one row of the wallet has to stay; its ledger is gone, so its balance is zero.
UPDATE platform_wallet SET balance_usd = 0, updated_at = NOW();
COMMIT;
SQL
echo "Database: deleted."

# The counters go on, so no ticket, account or payout number is used twice. The webhook address is a setting.
on_state "$check_state"'
  umask 077
  {
    echo "{"
    grep -E "^  \"(next_ticket|next_account|next_payout|webhook_url)\": " "$1" | sed "s/,*\$/,/"
    echo "  \"clients\": {},"
    echo "  \"accounts\": {},"
    echo "  \"balances\": {}"
    echo "}"
  } > "$1.tmp" && mv "$1.tmp" "$1"
'
echo "Broker site: deleted."

docker start "${stopped[@]}" >/dev/null
started=("${stopped[@]}")
stopped=()
for container in "${started[@]}"; do
  for _ in $(seq 60); do
    health=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}running{{end}}' "$container")
    [ "$health" = starting ] || break
    sleep 2
  done
  echo "$container: $health"
  [ "$health" = healthy ] || [ "$health" = running ] || die "$container did not come back; the data is already deleted"
done
echo "Done."

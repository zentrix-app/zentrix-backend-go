# Production runbook

## Scope and prerequisites

This runbook covers the `go-core` services, with image instructions specific to
`auth-svc`. Production configuration and secrets must be supplied at runtime;
they must not be committed or baked into an image.

Required production controls:

- TLS to PostgreSQL (`sslmode=require` or stronger), Kafka, and Redis where
  supported.
- A secret manager and audited break-glass access.
- Synchronized UTC clocks, centralized structured logs, metrics, and tracing.
- Named owners, paging routes, RTO/RPO, and change/incident tickets.

The alert file assumes the metric names documented in "Monitoring contract"
below. Confirm exported names and labels in staging before enabling paging.

## Build and deploy auth-svc

Build from the service directory:

```sh
docker build --pull -t registry.example/auth-svc:"$IMAGE_TAG" services/auth-svc
docker run --rm -p 8080:8080 \
  --read-only --tmpfs /tmp --tmpfs /app/log:uid=10001,gid=10001 \
  --mount type=bind,src=/run/secrets/auth-config.yaml,dst=/app/configs/config.yaml,readonly \
  --env-file /run/secrets/auth-svc.env \
  registry.example/auth-svc:"$IMAGE_TAG"
```

The container runs as UID/GID `10001`, and `/health` is its liveness endpoint.
Use a separate dependency-aware readiness check at the orchestrator or gateway
until the service exports one. Set `AUTH_HEALTHCHECK_URL` if the mounted config
uses a port other than 8080. The image intentionally contains no config YAML.

Runtime environment variables currently read by `auth-svc`:

- `APP_ENV`, `CONFIG_PATH`, `SERVER_ADDRESS`: runtime mode, config location,
  and listen address.
- `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_SSLMODE`.
- `REDIS_ADDRESS`, `REDIS_PASSWORD`, `KAFKA_BROKERS` (comma-separated).
- `AUTH_JWT_SECRET`: HMAC signing secret shared with the validating gateway.
- `DATA_ENCRYPTION_KEY`: application data-encryption key.
- `BINANCE_BASE_URL`, `BINANCE_API_KEY`, `BINANCE_API_SECRET`,
  `BINANCE_RECV_WINDOW`, `BINANCE_TIMEOUT_SECONDS`.
- `MAILJET_API_KEY`, `MAILJET_SECRET_KEY`: outbound email credentials.

Pool sizes, Kafka acknowledgements/topics, Redis tuning, JWT key ID/expiry, and
non-secret email settings come from the mounted YAML. Keep production secrets
out of that file even where a YAML fallback is technically accepted.

## Database migrations

The service contains checksum-tracked embedded SQL migrations. They must be
invoked by one explicitly designated release job; do not infer that ordinary
application startup applies them. A schema-changing release is blocked unless
the release artifact exposes a reviewed migration command and the owning team
has documented that exact command.

For each migration:

1. Take and verify a fresh base backup; confirm recent WAL archival and replica
   health.
2. Test upgrade and application rollback against a production-sized clone.
3. Prefer expand/contract changes. Add nullable columns/indexes first, deploy
   compatible code, backfill in bounded batches, then enforce constraints later.
4. Record lock and statement timeouts. Use concurrent/online index operations
   where available and monitor locks, replication lag, and error rate.
5. Run the approved migration once from a dedicated job, never from every app
   replica. Record its checksum and resulting schema version.
6. Run smoke checks and invariants. Do not use a destructive down migration to
   roll back under pressure; roll application code forward/back while retaining
   the expanded schema.

## PostgreSQL backup and PITR

PITR requires `wal_level=replica` or higher, `archive_mode=on`, and a durable
`archive_command` that does not overwrite an existing WAL object. Encrypt the
WAL archive and backup destination, make them immutable where possible, and
place them in a separate failure domain. Monitor `pg_stat_archiver.failed_count`
and time since `last_archived_time`.

Run the backup script from a hardened backup worker with matching PostgreSQL
client major version. Supply authentication through `PGPASSFILE`, `.pgpass`, or
the platform secret injection mechanism; never put a password in command
history.

```sh
PGHOST=db.internal PGPORT=5432 PGUSER=backup \
BACKUP_ROOT=/backup/postgres RETENTION_DAYS=14 \
  sh scripts/postgres/backup-pitr.sh
```

The role needs `REPLICATION` and connection access, not application-table write
permissions. Copy the completed backup off-host only after `pg_verifybackup`
succeeds. Retention must exceed the declared PITR window, including every WAL
segment from the oldest retained base backup.

Verify restore at least monthly and after PostgreSQL changes. Use an isolated,
disposable host with no public listener and enough space for a full copy:

```sh
BACKUP_DIR=/backup/postgres/base-YYYYMMDDTHHMMSSZ \
WAL_ARCHIVE_DIR=/backup/postgres/wal \
VERIFY_ROOT=/var/tmp/pitr-check VERIFY_PORT=55432 \
RECOVERY_TARGET_TIME='2026-09-29 08:00:00+00' \
  sh scripts/postgres/verify-pitr-restore.sh
```

Inspect business invariants in the restored instance before declaring success.
Record recovery target, elapsed time (RTO), latest recoverable transaction
(RPO), backup/WAL identifiers, checks performed, and operator. The verification
script deletes its disposable copy unless `KEEP_VERIFY_DATA=1`.

## Secret and key rotation

General procedure:

1. Create a new version in the secret manager; never log or paste its value into
   tickets.
2. Grant least privilege, deploy consumers that can use the new version, and
   verify authentication and error metrics.
3. Switch producers/signers, wait through the overlap window, then revoke the
   old version.
4. Confirm revocation, update inventory and expiry dates, and audit access.

For `AUTH_JWT_SECRET`, the current service supports only one signing secret.
Coordinate the gateway and service cutover as one change. Existing tokens signed
with the old secret become invalid, so schedule the change, communicate forced
reauthentication, rotate during low traffic, and keep an immediate rollback
version in the secret manager. Do not run old and new service replicas
concurrently with different single secrets.

Rotate database, Redis, Kafka, and Mailjet credentials with overlapping
identities where the provider supports it. Revoke the old identity only after
all replicas and background workers have restarted and metrics show successful
use of the new identity.

## Binance API key controls

- Create a dedicated key per environment and workload. Enable only required
  read/trade permissions; disable withdrawals and universal-transfer permission.
- Restrict the key to stable production egress IP addresses. Alert on egress-IP
  drift and authentication failures.
- Use subaccounts to bound exposure and separate strategies. Apply exchange and
  internal notional/order-rate limits plus a kill switch.
- Store key and secret only in the secret manager. Treat query strings and
  signatures as sensitive log fields.
- Before rotation, add the new allowlisted key, canary read-only calls, then a
  minimum-size controlled order if policy permits. Switch traffic, monitor, and
  revoke the old key.
- On suspected compromise, disable trading, revoke the key at Binance, preserve
  audit logs, reconcile balances/orders/trades, and invoke incident response.

## Operational triage

### Kafka lag or outbox backlog

1. Determine affected consumer group, topic, partitions, and oldest event.
2. Check broker health, partition leadership, rebalances, consumer errors,
   database latency, and outbox publisher leases.
3. Scale consumers only when partition count and downstream capacity permit.
   Do not purge or skip messages to reduce a graph.
4. For poison messages, preserve the payload and headers, use the approved
   dead-letter process, fix idempotency, then replay by event ID/range.
5. Compare committed offsets with durable side effects. Reconcile before closing.

### Ledger imbalance

Treat any non-zero imbalance as a critical financial incident. Freeze affected
posting, settlement, and withdrawals without stopping evidence collection.
Capture ledger/account/currency dimensions and the first divergent transaction.
Verify double-entry sums using a read-only consistent snapshot. Trace duplicate,
missing, reordered, or partial postings through idempotency keys and outbox
events. Never edit balances directly; apply a reviewed compensating entry with
an audit reference after root cause and scope are known.

### Reconciliation mismatch

Pause automation that could widen the mismatch. Preserve internal balances,
Binance balances, open orders, trades, deposits, withdrawals, timestamps, and
cursor/checkpoint values. Normalize currency precision and event-time windows,
then classify timing difference versus permanent mismatch. Replay safely from
the last known-good checkpoint. Any correction requires two-person review and a
durable link to the source exchange event.

### Database pool saturation

Check database reachability, active sessions, lock waits, slow queries, and
recent deploys. Reduce admission or background concurrency before increasing
pool size; raising every replica's pool can exhaust PostgreSQL. Cancel only
identified safe queries, and never terminate migrations blindly.

## Rollback

Use an immutable prior image digest, not a rebuilt tag. Confirm it is compatible
with the current expanded schema and secrets. Stop rollout, retain logs and
metrics, deploy the prior digest gradually, and run `/health`, login, token
validation, outbox, and data-invariant checks. If writes are corrupting
financial state, disable the write path first. Database PITR is a disaster
recovery operation, not a routine application rollback; it requires incident
command, a declared recovery target, reconciliation of post-target events, and
stakeholder approval.

## Incident response

1. Page the service owner and incident commander; open a timestamped incident
   record and assign operations, communications, and investigation roles.
2. State impact, scope, start time, and current hypothesis separately. Preserve
   logs, traces, metrics, audit records, deployment digests, offsets, and
   exchange evidence.
3. Contain with the least destructive control: stop rollout, rate limit, disable
   a feature, freeze affected financial operations, or revoke a compromised key.
4. Communicate on the agreed cadence. Do not expose credentials, personal data,
   or unverified financial amounts.
5. Recover using reviewed commands, verify technical and business invariants,
   reconcile all delayed/replayed events, and monitor through a full workload
   cycle.
6. Close only after owners accept residual risk. Rotate exposed credentials and
   produce a blameless post-incident review with corrective actions and dates.

## Monitoring contract

`monitoring/prometheus/production-alerts.yml` expects:

- `up`, `http_requests_total{job,status}`
- `kafka_consumergroup_lag{consumergroup,topic}`
- `outbox_pending_messages{service}`,
  `outbox_oldest_pending_age_seconds{service}`
- `binance_api_requests_total{service,result}`
- `ledger_imbalance_amount{ledger}`, `reconciliation_mismatch_count{service}`
- `db_pool_connections{service,state}`, `db_pool_max_connections{service}`,
  `db_pool_wait_count_total{service}`

Keep labels low-cardinality: never use user, account, order, transaction, or
error-message values as metric labels. Tune thresholds from staging/load-test
baselines and production SLOs. Missing application instrumentation means an
alert cannot fire; validate every rule with representative test series before
routing it to paging.

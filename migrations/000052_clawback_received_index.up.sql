-- migrate:no-transaction
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_clawback_received;
-- migrate:next
-- The overview looks up the last recall on every load; without this a broker with few recalls costs a scan of all trades.
CREATE INDEX CONCURRENTLY ix_transactions_clawback_received ON transactions (tenant_id, received_at DESC, id DESC) WHERE type = 'CLAWBACK';

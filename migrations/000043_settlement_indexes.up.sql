-- migrate:no-transaction
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_unsettled;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_transactions_unsettled ON transactions (tenant_id, close_time) WHERE settlement_id IS NULL;
-- migrate:next
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_settlement;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_transactions_settlement ON transactions (settlement_id) WHERE settlement_id IS NOT NULL;
-- migrate:next
DROP INDEX CONCURRENTLY IF EXISTS ix_commission_transactions_held;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_commission_transactions_held ON commission_transactions (transaction_id) WHERE held;

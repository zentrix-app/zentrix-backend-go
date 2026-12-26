-- migrate:no-transaction
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_commission_transactions_beneficiary_time;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_commission_transactions_beneficiary_time ON commission_transactions (beneficiary_tenant_user_id, created_at);
-- migrate:next
-- The new index starts with the same column.
DROP INDEX CONCURRENTLY IF EXISTS ix_commission_transactions_beneficiary;

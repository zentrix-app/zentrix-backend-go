-- migrate:no-transaction
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_wallet_ledgers_wallet_time;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_wallet_ledgers_wallet_time ON wallet_ledgers (wallet_account_id, created_at DESC, id DESC);
-- migrate:next
-- The new index starts with the same column.
DROP INDEX CONCURRENTLY IF EXISTS ix_wallet_ledgers_wallet;

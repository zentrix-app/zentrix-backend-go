-- migrate:no-transaction
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_auto_withdraw_configs_enabled;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_auto_withdraw_configs_enabled ON auto_withdraw_configs (last_attempt_at) WHERE enabled;

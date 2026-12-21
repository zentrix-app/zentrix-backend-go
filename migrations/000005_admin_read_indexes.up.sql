-- Indexes for the read-only admin API (/api/v1/admin/*).
CREATE INDEX IF NOT EXISTS ix_transactions_received_at ON transactions (received_at);
CREATE INDEX IF NOT EXISTS ix_transactions_tenant_close_time ON transactions (tenant_id, close_time);
CREATE INDEX IF NOT EXISTS ix_transactions_trading_account ON transactions (trading_account_id);
CREATE INDEX IF NOT EXISTS ix_withdrawals_requested_at ON withdrawals (requested_at);

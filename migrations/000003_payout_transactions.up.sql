-- 15. PayoutTransaction – Quản lý trạng thái lệnh rút trên blockchain BSC (EVM BEP-20)
CREATE TABLE IF NOT EXISTS payout_transactions (
    withdrawal_id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    tenant_user_id UUID NOT NULL,
    recipient_email VARCHAR(255),
    to_address VARCHAR(42) NOT NULL,
    receive_amount NUMERIC(28,6) NOT NULL,
    tx_hash VARCHAR(66) NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'BROADCAST',
    broadcast_at TIMESTAMPTZ NOT NULL,
    confirmed_block BIGINT,
    failure_reason VARCHAR(500),
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_payout_transactions_tenant ON payout_transactions(tenant_id);
CREATE INDEX IF NOT EXISTS idx_payout_transactions_status ON payout_transactions(status);
CREATE INDEX IF NOT EXISTS idx_payout_transactions_tx_hash ON payout_transactions(tx_hash);


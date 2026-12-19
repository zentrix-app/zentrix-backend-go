-- Stores per-user auto-withdraw preferences managed via /api/v1/wallet/auto-withdraw.
CREATE TABLE IF NOT EXISTS auto_withdraw_configs (
    tenant_id      UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    enabled        BOOLEAN NOT NULL DEFAULT FALSE,
    threshold      NUMERIC(20, 6) NOT NULL DEFAULT 100.000000 CHECK (threshold > 0),
    user_wallet_id UUID REFERENCES user_wallets(id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, tenant_user_id)
);

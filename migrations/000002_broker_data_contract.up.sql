-- Broker data contract v1 (docs/business/broker-data-contract.md)

-- 1. A broker reports trading accounts (ACCOUNT_UPSERT) that may belong to a
--    client who has not logged in to Zentrix yet. The account is then stored
--    with the broker's client id only, and claimed by the membership whose
--    external_user_uuid equals that client id once it exists.
ALTER TABLE trading_accounts ALTER COLUMN tenant_user_id DROP NOT NULL;
ALTER TABLE trading_accounts ADD COLUMN IF NOT EXISTS external_client_id VARCHAR(100);
CREATE INDEX IF NOT EXISTS ix_trading_accounts_client ON trading_accounts (tenant_id, external_client_id);
-- A trade can arrive for an account the broker has not described yet; the row
-- is then created from the trade alone and the platform stays unknown (NULL)
-- until ACCOUNT_UPSERT fills it, instead of guessing MT5.
ALTER TABLE trading_accounts ALTER COLUMN platform DROP NOT NULL;
ALTER TABLE trading_accounts ALTER COLUMN platform DROP DEFAULT;

-- 2. Trades of accounts nobody owns yet are kept by the tenant's F0 (100%), so
--    the transaction has no trader.
ALTER TABLE transactions ALTER COLUMN tenant_user_id DROP NOT NULL;

-- 3. Exactly one F0 per tenant: unlinked trades go to "the" F0 of the broker.
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_one_f0 ON tenant_users (tenant_id) WHERE role = 'F0';

-- 4. Client information reported by the broker (CLIENT_UPSERT): partner / IB
--    status. It is a hint for the admin when choosing the F0; it never changes
--    the Zentrix tree by itself.
CREATE TABLE IF NOT EXISTS broker_clients (
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    external_client_id VARCHAR(100) NOT NULL,
    is_partner BOOLEAN NOT NULL DEFAULT FALSE,
    partner_code VARCHAR(100),
    reported_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, external_client_id)
);
CREATE INDEX IF NOT EXISTS ix_broker_clients_partner ON broker_clients (tenant_id) WHERE is_partner;

-- 5. Daily statements received by push (upload) or pull, for audit. Lines are
--    idempotent by their own keys (ticket, clawback_id), so a statement can be
--    processed again safely.
CREATE TABLE IF NOT EXISTS broker_statements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    statement_date DATE NOT NULL,
    source VARCHAR(16) NOT NULL,
    status VARCHAR(16) NOT NULL,
    lines_total INT NOT NULL DEFAULT 0,
    lines_accepted INT NOT NULL DEFAULT 0,
    lines_rejected INT NOT NULL DEFAULT 0,
    error TEXT,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_broker_statements_source CHECK (source IN ('PULL', 'UPLOAD')),
    CONSTRAINT ck_broker_statements_status CHECK (status IN ('PROCESSED', 'PARTIAL', 'FAILED'))
);
CREATE INDEX IF NOT EXISTS ix_broker_statements_tenant_date ON broker_statements (tenant_id, statement_date);

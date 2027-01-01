-- Automatic settlement: each broker's schedule, the wallets it pays from and the USDT the treasury received.
-- No row means MANUAL. last_cutoff is the end of the last scheduled period that was handled, even when nothing was owed.
CREATE TABLE settlement_rules (
    tenant_id UUID PRIMARY KEY REFERENCES tenants(id),
    mode VARCHAR(16) NOT NULL CHECK (mode IN ('MANUAL', 'DAILY', 'WEEKLY', 'MONTHLY', 'REALTIME')),
    last_cutoff TIMESTAMPTZ,
    -- The first day whose statement stops the realtime release; NULL while nothing does.
    blocked_date DATE,
    updated_by UUID NOT NULL REFERENCES admins(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- A sending wallet names its broker, so one address belongs to one broker only. Addresses are lower case.
CREATE TABLE broker_wallets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    address VARCHAR(42) NOT NULL UNIQUE CHECK (address = LOWER(address)),
    label VARCHAR(100) NOT NULL DEFAULT '',
    created_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX ix_broker_wallets_tenant ON broker_wallets (tenant_id);
-- One confirmed USDT transfer to the treasury. tenant_id stays NULL until its sender is a broker's wallet.
-- remaining_usd is what no settlement has used; amount_usd - remaining_usd is the sum of the payments that point here.
CREATE TABLE broker_deposits (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    chain_id BIGINT NOT NULL,
    token VARCHAR(42) NOT NULL,
    treasury VARCHAR(42) NOT NULL,
    tx_hash VARCHAR(66) NOT NULL CHECK (tx_hash = LOWER(tx_hash)),
    log_index INT NOT NULL,
    block_number BIGINT NOT NULL,
    from_address VARCHAR(42) NOT NULL CHECK (from_address = LOWER(from_address)),
    amount_usd NUMERIC(20,6) NOT NULL CHECK (amount_usd > 0),
    remaining_usd NUMERIC(20,6) NOT NULL CHECK (remaining_usd >= 0 AND remaining_usd <= amount_usd),
    received_at TIMESTAMPTZ NOT NULL,
    tenant_id UUID REFERENCES tenants(id),
    ignored_at TIMESTAMPTZ,
    ignore_reason VARCHAR(500) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (ignored_at IS NULL OR tenant_id IS NULL),
    UNIQUE (chain_id, tx_hash, log_index)
);
CREATE INDEX ix_broker_deposits_received ON broker_deposits (received_at DESC, id);
CREATE INDEX ix_broker_deposits_tenant ON broker_deposits (tenant_id, received_at DESC);
CREATE INDEX ix_broker_deposits_waiting ON broker_deposits (tenant_id, received_at, id) WHERE remaining_usd > 0 AND tenant_id IS NOT NULL;
CREATE INDEX ix_broker_deposits_unknown ON broker_deposits (from_address) WHERE tenant_id IS NULL AND ignored_at IS NULL;
-- How far the chain was read for one treasury; checked_at moves on every successful read.
CREATE TABLE deposit_cursors (
    chain_id BIGINT NOT NULL,
    token VARCHAR(42) NOT NULL,
    treasury VARCHAR(42) NOT NULL,
    last_block BIGINT NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (chain_id, token, treasury)
);

-- created_by and recorded_by are NULL for what the server did by itself.
-- settled_usd is the expected amount at the release, which never changes afterwards; NULL when an older server released it.
ALTER TABLE broker_settlements
    ADD COLUMN source VARCHAR(16) NOT NULL DEFAULT 'MANUAL' CHECK (source IN ('MANUAL', 'SCHEDULE', 'REALTIME')),
    ADD COLUMN settled_usd NUMERIC(20,6),
    ALTER COLUMN created_by DROP NOT NULL,
    ADD CONSTRAINT ck_broker_settlements_creator CHECK (source <> 'MANUAL' OR created_by IS NOT NULL);
UPDATE broker_settlements s SET settled_usd = (SELECT COALESCE(SUM(t.rebate_usd), 0) FROM transactions t WHERE t.settlement_id = s.id)
WHERE s.status = 'RELEASED';
ALTER TABLE broker_settlement_payments
    ADD COLUMN deposit_id UUID REFERENCES broker_deposits(id),
    ALTER COLUMN recorded_by DROP NOT NULL,
    ADD CONSTRAINT ck_broker_settlement_payments_recorder CHECK (deposit_id IS NOT NULL OR recorded_by IS NOT NULL);
CREATE INDEX ix_broker_settlement_payments_deposit ON broker_settlement_payments (deposit_id) WHERE deposit_id IS NOT NULL;
-- One transfer may pay several settlements, so only hand-typed references stay unique.
DROP INDEX ux_broker_settlement_payments_ref;
CREATE UNIQUE INDEX ux_broker_settlement_payments_ref ON broker_settlement_payments (tenant_id, reference) WHERE deposit_id IS NULL;
CREATE INDEX ix_broker_settlements_realtime ON broker_settlements (tenant_id, created_at DESC) WHERE source = 'REALTIME';

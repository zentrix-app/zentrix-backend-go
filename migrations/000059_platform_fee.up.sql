-- Zentrix's fee per lot: taken out of each trade's rebate before the F0, F1 and F2 split the rest.
-- symbol '*' is the broker's default. A rate applies to trades closed in [effective_from, effective_to).
CREATE TABLE platform_fee_rates (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    symbol VARCHAR(20) NOT NULL CHECK (symbol <> '' AND symbol = UPPER(symbol)),
    usd_per_lot NUMERIC(20,6) NOT NULL CHECK (usd_per_lot >= 0),
    effective_from TIMESTAMPTZ NOT NULL,
    effective_to TIMESTAMPTZ CHECK (effective_to > effective_from),
    created_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX ux_platform_fee_rates_current ON platform_fee_rates (tenant_id, symbol) WHERE effective_to IS NULL;
CREATE INDEX ix_platform_fee_rates_history ON platform_fee_rates (tenant_id, symbol, effective_from DESC);

-- platform_fee_usd has the sign of rebate_usd: a recall gives its part of the fee back. rebate_usd stays what the broker pays.
-- platform_fee_held is TRUE until the settlement is released; the fee is then in platform_wallet.
ALTER TABLE transactions
    ADD COLUMN platform_fee_usd NUMERIC(20,6) NOT NULL DEFAULT 0,
    ADD COLUMN platform_fee_per_lot NUMERIC(20,6),
    ADD COLUMN platform_fee_held BOOLEAN NOT NULL DEFAULT FALSE,
    ADD CONSTRAINT ck_transactions_platform_fee CHECK (platform_fee_usd * rebate_usd >= 0 AND ABS(platform_fee_usd) <= ABS(rebate_usd)) NOT VALID;

-- Money Zentrix took out of the treasury into its own wallet; a person sends it, the server only records it.
CREATE TABLE platform_transfers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    amount_usd NUMERIC(20,6) NOT NULL CHECK (amount_usd > 0),
    to_address VARCHAR(42) NOT NULL CHECK (to_address = LOWER(to_address)),
    tx_hash VARCHAR(66) NOT NULL CHECK (tx_hash = LOWER(tx_hash)),
    note VARCHAR(500) NOT NULL DEFAULT '',
    transferred_at TIMESTAMPTZ NOT NULL,
    recorded_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    voided_at TIMESTAMPTZ,
    voided_by UUID REFERENCES admins(id),
    void_reason VARCHAR(500) NOT NULL DEFAULT '',
    CHECK ((voided_at IS NULL) = (voided_by IS NULL))
);
CREATE UNIQUE INDEX ux_platform_transfers_tx ON platform_transfers (tx_hash) WHERE voided_at IS NULL;

-- One row: Zentrix's own balance. A recall after a transfer may make it negative.
CREATE TABLE platform_wallet (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    balance_usd NUMERIC(20,6) NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO platform_wallet DEFAULT VALUES;

-- amount_usd is signed; balance_after always equals the sum of all rows up to seq.
CREATE TABLE platform_ledgers (
    seq BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    type VARCHAR(16) NOT NULL CHECK (type IN ('FEE', 'CLAWBACK', 'TRANSFER', 'TRANSFER_VOID')),
    amount_usd NUMERIC(20,6) NOT NULL CHECK (amount_usd <> 0),
    balance_after NUMERIC(20,6) NOT NULL,
    tenant_id UUID REFERENCES tenants(id),
    settlement_id UUID REFERENCES broker_settlements(id),
    transaction_id UUID REFERENCES transactions(id),
    transfer_id UUID REFERENCES platform_transfers(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((type = 'FEE') = (settlement_id IS NOT NULL)),
    CHECK ((type = 'CLAWBACK') = (transaction_id IS NOT NULL)),
    CHECK ((type IN ('TRANSFER', 'TRANSFER_VOID')) = (transfer_id IS NOT NULL)),
    CHECK ((transfer_id IS NULL) = (tenant_id IS NOT NULL))
);
-- A settlement pays its fee once.
CREATE UNIQUE INDEX ux_platform_ledgers_settlement ON platform_ledgers (settlement_id) WHERE settlement_id IS NOT NULL;
CREATE UNIQUE INDEX ux_platform_ledgers_transaction ON platform_ledgers (transaction_id) WHERE transaction_id IS NOT NULL;
CREATE INDEX ix_platform_ledgers_tenant ON platform_ledgers (tenant_id, created_at DESC) WHERE tenant_id IS NOT NULL;

-- A server older than this migration does not know the fee. It must fail here instead of losing the fee or charging members for it.
CREATE FUNCTION reject_release_with_held_fee() RETURNS trigger AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM transactions WHERE settlement_id = NEW.id AND platform_fee_held) THEN
        RAISE EXCEPTION 'settlement % still holds money that was not released', NEW.id;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER tr_broker_settlements_held_fee BEFORE UPDATE OF status ON broker_settlements
    FOR EACH ROW WHEN (NEW.status = 'RELEASED' AND OLD.status <> 'RELEASED') EXECUTE FUNCTION reject_release_with_held_fee();

CREATE FUNCTION reject_recall_without_fee() RETURNS trigger AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM transactions WHERE id = NEW.original_transaction_id AND platform_fee_usd <> 0) THEN
        RAISE EXCEPTION 'recall % does not state its part of the original', NEW.external_transaction_id;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER tr_transactions_recall_fee BEFORE INSERT ON transactions
    FOR EACH ROW WHEN (NEW.type = 'CLAWBACK' AND NEW.platform_fee_per_lot IS NULL) EXECUTE FUNCTION reject_recall_without_fee();

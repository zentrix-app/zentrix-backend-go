-- What each broker owes and has paid. New tables only.
-- A settlement covers every transaction with close_time < cutoff that no earlier settlement took; its expected amount is
-- the live sum of transactions.rebate_usd, so a clawback of an unpaid trade lowers it.
CREATE TABLE IF NOT EXISTS broker_settlements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    cutoff TIMESTAMPTZ NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'RELEASED')),
    note VARCHAR(500) NOT NULL DEFAULT '',
    created_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    released_at TIMESTAMPTZ,
    CHECK ((status = 'RELEASED') = (released_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS ix_broker_settlements_tenant ON broker_settlements (tenant_id, cutoff DESC);
CREATE TABLE IF NOT EXISTS broker_settlement_payments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    settlement_id UUID NOT NULL REFERENCES broker_settlements(id),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    amount_usd NUMERIC(20,6) NOT NULL CHECK (amount_usd > 0),
    reference VARCHAR(120) NOT NULL,
    note VARCHAR(500) NOT NULL DEFAULT '',
    paid_at TIMESTAMPTZ NOT NULL,
    recorded_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- One bank transfer is recorded once per broker, whatever settlement it is typed into.
CREATE UNIQUE INDEX IF NOT EXISTS ux_broker_settlement_payments_ref ON broker_settlement_payments (tenant_id, reference);
CREATE INDEX IF NOT EXISTS ix_broker_settlement_payments_settlement ON broker_settlement_payments (settlement_id);

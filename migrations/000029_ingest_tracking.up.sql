-- Accepted trades and clawbacks of each statement, compared with transactions by the reconciliation report. New tables only.
CREATE TABLE IF NOT EXISTS broker_statement_lines (
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('TRADE', 'CLAWBACK')),
    ref VARCHAR(120) NOT NULL,
    statement_date DATE NOT NULL,
    amount_usd NUMERIC(20,6) NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, kind, ref)
);
CREATE INDEX IF NOT EXISTS ix_broker_statement_lines_date ON broker_statement_lines (tenant_id, statement_date);
-- Broker data that was refused: STATEMENT and WEBHOOK rows by broker-svc, WALLET rows by the commission engine.
CREATE TABLE IF NOT EXISTS ingest_failures (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    source VARCHAR(16) NOT NULL CHECK (source IN ('STATEMENT', 'WEBHOOK', 'WALLET')),
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('CLIENT', 'ACCOUNT', 'TRADE', 'CLAWBACK')),
    ref VARCHAR(120) NOT NULL,
    statement_date DATE,
    payload JSONB NOT NULL,
    reason VARCHAR(500) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'RESOLVED', 'IGNORED')),
    attempts INT NOT NULL DEFAULT 1,
    resolved_by UUID REFERENCES admins(id),
    resolved_note VARCHAR(500) NOT NULL DEFAULT '',
    resolved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- A line refused again updates its open row instead of adding one.
CREATE UNIQUE INDEX IF NOT EXISTS ux_ingest_failures_open ON ingest_failures (tenant_id, source, kind, ref) WHERE status = 'OPEN';
CREATE INDEX IF NOT EXISTS ix_ingest_failures_list ON ingest_failures (status, created_at DESC);
-- Statements a broker's own account uploaded; money moves only after a super admin approves one.
CREATE TABLE IF NOT EXISTS statement_submissions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    statement_date DATE NOT NULL,
    file_name VARCHAR(255) NOT NULL DEFAULT '',
    payload JSONB NOT NULL,
    trade_count INT NOT NULL,
    clawback_count INT NOT NULL,
    rebate_total_usd NUMERIC(20,6) NOT NULL,
    clawback_total_usd NUMERIC(20,6) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED')),
    reject_reason VARCHAR(500) NOT NULL DEFAULT '',
    submitted_by UUID NOT NULL REFERENCES admins(id),
    reviewed_by UUID REFERENCES admins(id),
    reviewed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_statement_submissions_pending ON statement_submissions (tenant_id, statement_date) WHERE status = 'PENDING';
CREATE INDEX IF NOT EXISTS ix_statement_submissions_list ON statement_submissions (tenant_id, created_at DESC);

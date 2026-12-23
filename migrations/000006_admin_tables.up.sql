-- Tables, trigger and seeds of the admin operations module. Touches no table the running server uses:
-- foreign keys to admins, tenants, tenant_users and wallet_accounts follow in 000013-000016, one referenced table at a time.

-- Manual wallet adjustment (ledger rows use type ADJUSTMENT, reference ADMIN -> wallet_adjustments.id)
CREATE TABLE IF NOT EXISTS wallet_adjustments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    tenant_user_id UUID NOT NULL,
    wallet_account_id UUID NOT NULL,
    amount NUMERIC(20,6) NOT NULL,
    reason VARCHAR(500) NOT NULL,
    idempotency_key VARCHAR(64) NOT NULL,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_wallet_adjustments_amount CHECK (amount <> 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_wallet_adjustments_idempotency ON wallet_adjustments (tenant_id, idempotency_key);

-- Tenants an OPERATOR may see when all_tenants is false
CREATE TABLE IF NOT EXISTS admin_tenant_scopes (
    admin_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    PRIMARY KEY (admin_id, tenant_id)
);

-- Append-only audit log
CREATE TABLE IF NOT EXISTS admin_audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_id UUID,
    action VARCHAR(64) NOT NULL,
    category VARCHAR(24) NOT NULL,
    tenant_id UUID,
    target_type VARCHAR(32) NOT NULL,
    target_id VARCHAR(64) NOT NULL,
    old_value JSONB,
    new_value JSONB,
    ip_address VARCHAR(64),
    user_agent VARCHAR(500),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ix_admin_audit_logs_created ON admin_audit_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS ix_admin_audit_logs_tenant ON admin_audit_logs (tenant_id, created_at DESC);
CREATE OR REPLACE FUNCTION reject_admin_audit_log_change() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'admin_audit_logs is append-only';
END $$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS tr_admin_audit_logs_append_only ON admin_audit_logs;
CREATE TRIGGER tr_admin_audit_logs_append_only
    BEFORE UPDATE OR DELETE OR TRUNCATE ON admin_audit_logs
    FOR EACH STATEMENT EXECUTE FUNCTION reject_admin_audit_log_change();

-- Per-tenant broker connection, read by broker-svc; secrets use the DATA_ENCRYPTION_KEY cipher
CREATE TABLE IF NOT EXISTS broker_connections (
    tenant_id UUID PRIMARY KEY,
    webhook_secret_enc TEXT,
    statement_url VARCHAR(500),
    statement_token_enc TEXT,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    updated_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- SaaS plans, subscriptions, invoices
CREATE TABLE IF NOT EXISTS plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tier VARCHAR(16) NOT NULL CHECK (tier IN ('STARTER', 'GROWTH', 'ENTERPRISE')),
    name VARCHAR(80) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    monthly_price_usd NUMERIC(20,6) NOT NULL CHECK (monthly_price_usd >= 0),
    revenue_share_pct NUMERIC(5,2) NOT NULL DEFAULT 0 CHECK (revenue_share_pct BETWEEN 0 AND 100),
    limits JSONB NOT NULL DEFAULT '{}',
    features JSONB NOT NULL DEFAULT '[]',
    is_public BOOLEAN NOT NULL DEFAULT FALSE,
    archived_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    plan_id UUID NOT NULL REFERENCES plans(id),
    status VARCHAR(16) NOT NULL CHECK (status IN ('TRIALING', 'ACTIVE', 'PAST_DUE', 'CANCELED')),
    cycle VARCHAR(8) NOT NULL CHECK (cycle IN ('MONTHLY', 'YEARLY')),
    -- Plan terms captured when the row opens, so editing a plan never rewrites history
    monthly_price_usd NUMERIC(20,6) NOT NULL CHECK (monthly_price_usd >= 0),
    revenue_share_pct NUMERIC(5,2) NOT NULL CHECK (revenue_share_pct BETWEEN 0 AND 100),
    custom_price_usd NUMERIC(20,6) CHECK (custom_price_usd >= 0),
    started_at TIMESTAMPTZ NOT NULL,
    current_period_start TIMESTAMPTZ NOT NULL,
    current_period_end TIMESTAMPTZ NOT NULL,
    trial_ends_at TIMESTAMPTZ,
    ended_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (current_period_end > current_period_start)
);
-- One live subscription per tenant; ended rows are the history used for MRR
CREATE UNIQUE INDEX IF NOT EXISTS ux_subscriptions_tenant_live ON subscriptions (tenant_id) WHERE ended_at IS NULL;
CREATE SEQUENCE IF NOT EXISTS invoice_number_seq;
CREATE TABLE IF NOT EXISTS invoices (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    number VARCHAR(32) NOT NULL UNIQUE,
    tenant_id UUID NOT NULL,
    subscription_id UUID REFERENCES subscriptions(id),
    period_start TIMESTAMPTZ NOT NULL,
    period_end TIMESTAMPTZ NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT', 'SENT', 'PAID', 'VOID')),
    lines JSONB NOT NULL DEFAULT '[]',
    total_usd NUMERIC(20,6) NOT NULL,
    note VARCHAR(500),
    issued_at TIMESTAMPTZ,
    due_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_invoices_subscription_period ON invoices (subscription_id, period_start) WHERE status <> 'VOID';
CREATE TABLE IF NOT EXISTS invoice_payments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id UUID NOT NULL REFERENCES invoices(id),
    amount_usd NUMERIC(20,6) NOT NULL CHECK (amount_usd > 0),
    method VARCHAR(16) NOT NULL CHECK (method IN ('CARD', 'BANK_TRANSFER')),
    reference VARCHAR(120) NOT NULL,
    note VARCHAR(500),
    paid_at TIMESTAMPTZ NOT NULL,
    recorded_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (invoice_id, reference)
);

-- Feature flags; only keys that code really checks are seeded
CREATE TABLE IF NOT EXISTS feature_flags (
    key VARCHAR(64) PRIMARY KEY,
    name VARCHAR(120) NOT NULL,
    description VARCHAR(500) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS feature_flag_overrides (
    flag_key VARCHAR(64) NOT NULL REFERENCES feature_flags(key) ON DELETE CASCADE,
    tenant_id UUID NOT NULL,
    enabled BOOLEAN NOT NULL,
    PRIMARY KEY (flag_key, tenant_id)
);
-- auto_withdraw starts off so preferences saved before the worker existed never move money on deploy.
INSERT INTO feature_flags (key, name, description, enabled) VALUES
    ('withdrawals', 'Rút tiền', 'Cho phép người dùng tạo lệnh rút mới. Tắt khi bảo trì.', TRUE),
    ('auto_withdraw', 'Tự động rút', 'Cho phép hệ thống tự tạo lệnh rút theo ngưỡng người dùng đặt.', FALSE),
    ('statement_auto_pull', 'Tự động kéo sao kê', 'Cho phép kéo sao kê ngày của sàn theo lịch.', TRUE),
    ('ai_cashflow', 'AI dòng tiền', 'Cho phép trợ lý AI phân tích dòng tiền.', TRUE)
ON CONFLICT (key) DO NOTHING;

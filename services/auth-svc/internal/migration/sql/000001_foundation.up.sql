-- Squashed schema. This service records identity, IB tree, and transactions
-- the exchange sends (orders, fills, withdrawals, commission). It does not
-- store deposits, wallets, pair rules, or venue API keys.
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS users (
    id BIGSERIAL PRIMARY KEY,
    email VARCHAR(255) NOT NULL,
    username VARCHAR(50) NOT NULL,
    password_hash VARCHAR(255) NOT NULL,
    first_name VARCHAR(100) NOT NULL DEFAULT '',
    last_name VARCHAR(100) NOT NULL DEFAULT '',
    phone VARCHAR(30) NOT NULL DEFAULT '',
    avatar_url VARCHAR(512) NOT NULL DEFAULT '',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    is_verified BOOLEAN NOT NULL DEFAULT FALSE,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_users_row_version CHECK (row_version > 0),
    CONSTRAINT ck_users_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_active ON users (LOWER(email)) WHERE NOT is_deleted;
CREATE UNIQUE INDEX IF NOT EXISTS ux_users_username_active ON users (LOWER(username)) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS tenants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code VARCHAR(50) NOT NULL,
    name VARCHAR(200) NOT NULL,
    slug VARCHAR(100) NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'active',
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_tenants_status CHECK (status IN ('active', 'suspended', 'disabled')),
    CONSTRAINT ck_tenants_row_version CHECK (row_version > 0),
    CONSTRAINT ck_tenants_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenants_code_active ON tenants (LOWER(code)) WHERE NOT is_deleted;
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenants_slug_active ON tenants (LOWER(slug)) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_tenants_status ON tenants (status) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS levels (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    code VARCHAR(50) NOT NULL,
    name VARCHAR(100) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_levels_row_version CHECK (row_version > 0),
    CONSTRAINT ck_levels_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_levels_code_active ON levels (tenant_id, LOWER(code)) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_levels_tenant ON levels (tenant_id) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS tenant_users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    user_id BIGINT NOT NULL REFERENCES users(id),
    external_customer_id VARCHAR(100),
    parent_tenant_user_id UUID REFERENCES tenant_users(id),
    level_id UUID REFERENCES levels(id),
    kyc_status VARCHAR(24) NOT NULL DEFAULT 'pending',
    kyc_level SMALLINT NOT NULL DEFAULT 0,
    trading_status VARCHAR(24) NOT NULL DEFAULT 'enabled',
    status VARCHAR(24) NOT NULL DEFAULT 'active',
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_tenant_users_status CHECK (status IN ('invited', 'active', 'suspended', 'disabled')),
    CONSTRAINT ck_tenant_users_row_version CHECK (row_version > 0),
    CONSTRAINT ck_tenant_users_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_membership_active ON tenant_users (tenant_id, user_id) WHERE NOT is_deleted;
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_external_customer_active
    ON tenant_users (tenant_id, external_customer_id)
    WHERE external_customer_id IS NOT NULL AND NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_tenant_users_user ON tenant_users (user_id) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_tenant_users_level ON tenant_users (level_id) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_tenant_users_parent ON tenant_users (parent_tenant_user_id) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS api_clients (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    name VARCHAR(100) NOT NULL,
    client_id VARCHAR(100) NOT NULL,
    secret_hash VARCHAR(255) NOT NULL,
    scopes JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    expires_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_api_clients_scopes CHECK (jsonb_typeof(scopes) = 'array'),
    CONSTRAINT ck_api_clients_row_version CHECK (row_version > 0),
    CONSTRAINT ck_api_clients_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_api_clients_client_id_active ON api_clients (client_id) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_api_clients_tenant ON api_clients (tenant_id) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code VARCHAR(32) NOT NULL,
    name VARCHAR(100) NOT NULL,
    asset_type VARCHAR(24) NOT NULL,
    precision SMALLINT NOT NULL DEFAULT 8,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_assets_precision CHECK (precision BETWEEN 0 AND 38),
    CONSTRAINT ck_assets_row_version CHECK (row_version > 0),
    CONSTRAINT ck_assets_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_assets_code_active ON assets (UPPER(code)) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_assets_type ON assets (asset_type) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS orders (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    client_order_id VARCHAR(100) NOT NULL,
    exchange_order_id VARCHAR(120) NOT NULL DEFAULT '',
    market VARCHAR(40) NOT NULL,
    side VARCHAR(8) NOT NULL,
    order_type VARCHAR(16) NOT NULL,
    asset VARCHAR(16) NOT NULL,
    quantity NUMERIC(38,18) NOT NULL,
    limit_price NUMERIC(38,18),
    status VARCHAR(24) NOT NULL,
    failure_reason VARCHAR(500) NOT NULL DEFAULT '',
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_orders_side CHECK (side IN ('BUY', 'SELL')),
    CONSTRAINT ck_orders_status CHECK (status IN ('pending', 'submitted', 'rejected', 'filled', 'cancelled')),
    CONSTRAINT ck_orders_quantity CHECK (quantity > 0),
    CONSTRAINT ck_orders_row_version CHECK (row_version > 0),
    CONSTRAINT ck_orders_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_orders_tenant_client
    ON orders (tenant_id, client_order_id) WHERE NOT is_deleted;
CREATE UNIQUE INDEX IF NOT EXISTS ux_orders_tenant_exchange
    ON orders (tenant_id, exchange_order_id)
    WHERE exchange_order_id <> '' AND NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_orders_tenant_user ON orders (tenant_user_id) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_orders_status ON orders (status) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_orders_market ON orders (market) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS trade_fills (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    order_id UUID NOT NULL REFERENCES orders(id),
    exchange_fill_id VARCHAR(120) NOT NULL,
    asset VARCHAR(16) NOT NULL,
    quantity NUMERIC(38,18) NOT NULL,
    price NUMERIC(38,18) NOT NULL,
    fee_asset VARCHAR(16) NOT NULL DEFAULT '',
    fee_amount NUMERIC(38,18) NOT NULL DEFAULT 0,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_trade_fills_quantity CHECK (quantity > 0),
    CONSTRAINT ck_trade_fills_price CHECK (price > 0),
    CONSTRAINT ck_trade_fills_fee CHECK (fee_amount >= 0),
    CONSTRAINT ck_trade_fills_row_version CHECK (row_version > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_trade_fills_tenant_exchange
    ON trade_fills (tenant_id, exchange_fill_id);
CREATE INDEX IF NOT EXISTS ix_trade_fills_order ON trade_fills (order_id);

CREATE TABLE IF NOT EXISTS withdrawals (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    client_withdrawal_id VARCHAR(100) NOT NULL,
    exchange_withdrawal_id VARCHAR(120) NOT NULL DEFAULT '',
    asset VARCHAR(16) NOT NULL,
    amount NUMERIC(38,18) NOT NULL,
    destination VARCHAR(255) NOT NULL,
    network VARCHAR(50) NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL,
    failure_reason VARCHAR(500) NOT NULL DEFAULT '',
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_deleted BOOLEAN NOT NULL DEFAULT FALSE,
    deleted_by_type VARCHAR(32),
    deleted_by UUID,
    deleted_at TIMESTAMPTZ,
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_withdrawals_amount CHECK (amount > 0),
    CONSTRAINT ck_withdrawals_status CHECK (status IN ('pending', 'submitted', 'completed', 'rejected', 'cancelled')),
    CONSTRAINT ck_withdrawals_row_version CHECK (row_version > 0),
    CONSTRAINT ck_withdrawals_delete_audit CHECK (
        (NOT is_deleted AND deleted_at IS NULL AND deleted_by_type IS NULL AND deleted_by IS NULL)
        OR (is_deleted AND deleted_at IS NOT NULL AND deleted_by_type IS NOT NULL)
    )
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_withdrawals_tenant_client
    ON withdrawals (tenant_id, client_withdrawal_id) WHERE NOT is_deleted;
CREATE UNIQUE INDEX IF NOT EXISTS ux_withdrawals_tenant_exchange
    ON withdrawals (tenant_id, exchange_withdrawal_id)
    WHERE exchange_withdrawal_id <> '' AND NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_withdrawals_tenant_user ON withdrawals (tenant_user_id) WHERE NOT is_deleted;
CREATE INDEX IF NOT EXISTS ix_withdrawals_status ON withdrawals (status) WHERE NOT is_deleted;

CREATE TABLE IF NOT EXISTS commission_agreements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agreement_key VARCHAR(100) NOT NULL,
    version INTEGER NOT NULL,
    beneficiary_id UUID NOT NULL REFERENCES tenant_users(id),
    currency VARCHAR(16) NOT NULL,
    rate_basis_points BIGINT NOT NULL DEFAULT 0,
    fixed_amount_minor BIGINT NOT NULL DEFAULT 0,
    effective_from TIMESTAMPTZ NOT NULL,
    effective_to TIMESTAMPTZ,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_commission_agreements_terms CHECK (rate_basis_points >= 0 AND fixed_amount_minor >= 0),
    CONSTRAINT ck_commission_agreements_window CHECK (effective_to IS NULL OR effective_to > effective_from),
    CONSTRAINT ck_commission_agreements_row_version CHECK (row_version > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_commission_agreement_version
    ON commission_agreements (agreement_key, version);
CREATE INDEX IF NOT EXISTS ix_commission_agreements_effective
    ON commission_agreements (agreement_key, effective_from);
CREATE INDEX IF NOT EXISTS ix_commission_agreements_beneficiary
    ON commission_agreements (beneficiary_id);

CREATE TABLE IF NOT EXISTS commission_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agreement_id UUID NOT NULL REFERENCES commission_agreements(id),
    fill_id VARCHAR(120) NOT NULL,
    beneficiary_id UUID NOT NULL REFERENCES tenant_users(id),
    gross_amount_minor BIGINT NOT NULL,
    commission_amount_minor BIGINT NOT NULL,
    currency VARCHAR(16) NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_commission_transactions_amounts CHECK (
        gross_amount_minor >= 0 AND commission_amount_minor >= 0
    ),
    CONSTRAINT ck_commission_transactions_row_version CHECK (row_version > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_commission_fill_beneficiary
    ON commission_transactions (fill_id, beneficiary_id);
CREATE INDEX IF NOT EXISTS ix_commission_transactions_occurred
    ON commission_transactions (occurred_at);

CREATE TABLE IF NOT EXISTS reconciliation_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source VARCHAR(100) NOT NULL,
    as_of TIMESTAMPTZ NOT NULL,
    status VARCHAR(32) NOT NULL,
    total_count INTEGER NOT NULL,
    match_count INTEGER NOT NULL,
    mismatch_count INTEGER NOT NULL,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_reconciliation_runs_counts CHECK (
        total_count >= 0 AND match_count >= 0 AND mismatch_count >= 0
        AND match_count + mismatch_count = total_count
    ),
    CONSTRAINT ck_reconciliation_runs_row_version CHECK (row_version > 0)
);
CREATE INDEX IF NOT EXISTS ix_reconciliation_runs_as_of ON reconciliation_runs (as_of);

CREATE TABLE IF NOT EXISTS reconciliation_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id UUID NOT NULL REFERENCES reconciliation_runs(id),
    account_id VARCHAR(100) NOT NULL,
    currency VARCHAR(16) NOT NULL,
    internal_amount_minor BIGINT NOT NULL,
    external_amount_minor BIGINT NOT NULL,
    difference_minor BIGINT NOT NULL,
    reason VARCHAR(100) NOT NULL,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_reconciliation_items_row_version CHECK (row_version > 0)
);
CREATE INDEX IF NOT EXISTS ix_reconciliation_items_run ON reconciliation_items (run_id);
CREATE INDEX IF NOT EXISTS ix_reconciliation_items_account ON reconciliation_items (account_id);

CREATE TABLE IF NOT EXISTS integration_events (
    id CHAR(36) PRIMARY KEY,
    direction VARCHAR(6) NOT NULL,
    external_event_id VARCHAR(255) NOT NULL,
    event_type VARCHAR(255) NOT NULL,
    aggregate_id VARCHAR(255),
    payload JSONB NOT NULL,
    status VARCHAR(16) NOT NULL,
    retry_count INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    last_error_at TIMESTAMPTZ,
    next_retry_at TIMESTAMPTZ,
    claimed_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_integration_events_direction CHECK (direction IN ('INBOX', 'OUTBOX')),
    CONSTRAINT ck_integration_events_status CHECK (status IN ('PENDING', 'PROCESSING', 'COMPLETED', 'FAILED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_integration_events_external
    ON integration_events (direction, external_event_id);
CREATE INDEX IF NOT EXISTS ix_integration_events_claim
    ON integration_events (direction, status, next_retry_at, created_at);
CREATE INDEX IF NOT EXISTS ix_integration_events_type ON integration_events (event_type);

CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_type VARCHAR(32) NOT NULL,
    actor_id VARCHAR(100) NOT NULL,
    action VARCHAR(100) NOT NULL,
    resource_type VARCHAR(100) NOT NULL,
    resource_id VARCHAR(100) NOT NULL,
    before_json JSONB,
    after_json JSONB,
    changed_fields JSONB,
    result VARCHAR(32) NOT NULL,
    reason VARCHAR(500),
    request_id VARCHAR(100),
    correlation_id VARCHAR(100),
    trace_id VARCHAR(100),
    idempotency_key VARCHAR(100),
    ip_address VARCHAR(64),
    device_id VARCHAR(100),
    user_agent VARCHAR(512),
    service VARCHAR(100) NOT NULL,
    channel VARCHAR(50),
    occurred_at TIMESTAMPTZ NOT NULL,
    prev_hash VARCHAR(64) NOT NULL,
    event_hash VARCHAR(64) NOT NULL,
    created_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
    created_by UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    row_version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT ck_audit_logs_row_version CHECK (row_version > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_audit_logs_event_hash ON audit_logs (event_hash);
CREATE INDEX IF NOT EXISTS ix_audit_logs_actor ON audit_logs (actor_id);
CREATE INDEX IF NOT EXISTS ix_audit_logs_action ON audit_logs (action);
CREATE INDEX IF NOT EXISTS ix_audit_logs_resource ON audit_logs (resource_type, resource_id);
CREATE INDEX IF NOT EXISTS ix_audit_logs_occurred ON audit_logs (occurred_at);
CREATE INDEX IF NOT EXISTS ix_audit_logs_service ON audit_logs (service);

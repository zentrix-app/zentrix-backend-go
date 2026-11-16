-- Zentrix Affiliate Platform Foundation Schema
-- Generated to match docs/database/schema.md, docs/business/affiliate-spec.md,
-- docs/business/broker-data-contract.md and payout transaction requirements.

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- 1. Tenant – Sàn forex (Exness, XM...)
CREATE TABLE IF NOT EXISTS tenants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code VARCHAR(50) NOT NULL,
    name VARCHAR(200) NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
    sso_issuer VARCHAR(255) NOT NULL DEFAULT '',
    sso_client_id VARCHAR(255) NOT NULL DEFAULT '',
    sso_client_secret_enc TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_tenants_status CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DISABLED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenants_code ON tenants (LOWER(code));
CREATE INDEX IF NOT EXISTS ix_tenants_status ON tenants (status);

-- 2. User – Người dùng (Trader/IB đăng nhập qua SSO sàn, không mật khẩu)
CREATE TABLE IF NOT EXISTS users (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(200) NOT NULL DEFAULT '',
    email VARCHAR(255) NOT NULL,
    email_verified BOOLEAN NOT NULL DEFAULT FALSE,
    status VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_users_status CHECK (status IN ('ACTIVE', 'LOCKED', 'DISABLED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email ON users (LOWER(email));
CREATE INDEX IF NOT EXISTS ix_users_status ON users (status);

-- 3. Admin – Quản trị viên (Đăng nhập riêng qua email + mật khẩu bcrypt + 2FA TOTP)
CREATE TABLE IF NOT EXISTS admins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email VARCHAR(255) NOT NULL,
    password_hash VARCHAR(255) NOT NULL,
    totp_secret_enc TEXT NOT NULL DEFAULT '',
    role VARCHAR(24) NOT NULL DEFAULT 'OPERATOR',
    status VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
    last_login_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_admins_role CHECK (role IN ('SUPER_ADMIN', 'OPERATOR')),
    CONSTRAINT ck_admins_status CHECK (status IN ('ACTIVE', 'DISABLED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_admins_email ON admins (LOWER(email));

-- 4. TenantUser – Vị trí của user trong cây đại lý của một sàn (F0 / F1 / F2)
CREATE TABLE IF NOT EXISTS tenant_users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    user_id BIGINT NOT NULL REFERENCES users(id),
    external_user_uuid VARCHAR(100) NOT NULL,
    role VARCHAR(4) NOT NULL,
    referral_code VARCHAR(20),
    parent_tenant_user_id UUID REFERENCES tenant_users(id),
    tree_path VARCHAR(500) NOT NULL DEFAULT '',
    linked_at TIMESTAMPTZ,
    status VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_tenant_users_role CHECK (role IN ('F0', 'F1', 'F2')),
    CONSTRAINT ck_tenant_users_status CHECK (status IN ('ACTIVE', 'SUSPENDED', 'DISABLED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_membership ON tenant_users (tenant_id, user_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_external_uuid ON tenant_users (tenant_id, external_user_uuid);
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_referral_code ON tenant_users (tenant_id, UPPER(referral_code)) WHERE referral_code IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS ux_tenant_users_one_f0 ON tenant_users (tenant_id) WHERE role = 'F0';
CREATE INDEX IF NOT EXISTS ix_tenant_users_parent ON tenant_users (parent_tenant_user_id);
CREATE INDEX IF NOT EXISTS ix_tenant_users_tree_path ON tenant_users (tenant_id, tree_path);

-- 5. TradingAccount – Tài khoản giao dịch MT4/MT5
CREATE TABLE IF NOT EXISTS trading_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID REFERENCES tenant_users(id),
    external_client_id VARCHAR(100),
    account_number VARCHAR(50) NOT NULL,
    platform VARCHAR(8),
    account_type VARCHAR(16) NOT NULL DEFAULT 'STANDARD',
    currency VARCHAR(8) NOT NULL DEFAULT 'USD',
    status VARCHAR(24) NOT NULL DEFAULT 'ACTIVE',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_trading_accounts_platform CHECK (platform IN ('MT4', 'MT5')),
    CONSTRAINT ck_trading_accounts_type CHECK (account_type IN ('STANDARD', 'CENT')),
    CONSTRAINT ck_trading_accounts_status CHECK (status IN ('ACTIVE', 'ARCHIVED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_trading_accounts_number ON trading_accounts (tenant_id, account_number);
CREATE INDEX IF NOT EXISTS ix_trading_accounts_user ON trading_accounts (tenant_user_id);
CREATE INDEX IF NOT EXISTS ix_trading_accounts_client ON trading_accounts (tenant_id, external_client_id);

-- 6. CommissionAgreement – Giao kèo % (có lịch sử)
CREATE TABLE IF NOT EXISTS commission_agreements (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    parent_tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    child_tenant_user_id UUID REFERENCES tenant_users(id),
    rate NUMERIC(5,2) NOT NULL,
    effective_from TIMESTAMPTZ NOT NULL,
    effective_to TIMESTAMPTZ,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_commission_agreements_rate CHECK (rate >= 0.00 AND rate <= 100.00),
    CONSTRAINT ck_commission_agreements_window CHECK (effective_to IS NULL OR effective_to > effective_from)
);
CREATE INDEX IF NOT EXISTS ix_commission_agreements_lookup 
    ON commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, effective_from);

-- 7. Transaction – Lệnh đã đóng (hoặc lệnh thu hồi clawback từ sàn)
CREATE TABLE IF NOT EXISTS transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID REFERENCES tenant_users(id),
    trading_account_id UUID NOT NULL REFERENCES trading_accounts(id),
    external_transaction_id VARCHAR(120) NOT NULL,
    type VARCHAR(16) NOT NULL DEFAULT 'TRADE',
    original_transaction_id UUID REFERENCES transactions(id),
    symbol VARCHAR(20) NOT NULL,
    lots NUMERIC(12,2) NOT NULL DEFAULT 0.00,
    open_time TIMESTAMPTZ,
    close_time TIMESTAMPTZ NOT NULL,
    rebate_amount NUMERIC(20,6) NOT NULL,
    rebate_currency VARCHAR(8) NOT NULL DEFAULT 'USD',
    rebate_usd NUMERIC(20,6) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_transactions_type CHECK (type IN ('TRADE', 'CLAWBACK')),
    CONSTRAINT ck_transactions_status CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_transactions_tenant_external ON transactions (tenant_id, external_transaction_id);
CREATE INDEX IF NOT EXISTS ix_transactions_user ON transactions (tenant_user_id);
CREATE INDEX IF NOT EXISTS ix_transactions_close_time ON transactions (close_time);
CREATE INDEX IF NOT EXISTS ix_transactions_original ON transactions (original_transaction_id);

-- 8. CommissionTransaction – Hoa hồng của từng người (F0 / F1 / F2)
CREATE TABLE IF NOT EXISTS commission_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    transaction_id UUID NOT NULL REFERENCES transactions(id),
    beneficiary_tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    role VARCHAR(4) NOT NULL,
    r1_agreement_id UUID REFERENCES commission_agreements(id),
    r2_agreement_id UUID REFERENCES commission_agreements(id),
    r1_used NUMERIC(5,2),
    r2_used NUMERIC(5,2),
    base_amount NUMERIC(20,6) NOT NULL,
    commission_amount NUMERIC(20,6) NOT NULL,
    currency VARCHAR(8) NOT NULL DEFAULT 'USD',
    status VARCHAR(16) NOT NULL DEFAULT 'POSTED',
    reversal_of_id UUID REFERENCES commission_transactions(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_commission_transactions_role CHECK (role IN ('F0', 'F1', 'F2')),
    CONSTRAINT ck_commission_transactions_status CHECK (status IN ('POSTED', 'REVERSED'))
);
CREATE INDEX IF NOT EXISTS ix_commission_transactions_tx ON commission_transactions (transaction_id);
CREATE INDEX IF NOT EXISTS ix_commission_transactions_beneficiary ON commission_transactions (beneficiary_tenant_user_id);

-- 9. WalletAccount – Ví nội bộ (số dư Khả dụng, Đang xử lý, Đã rút)
CREATE TABLE IF NOT EXISTS wallet_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    currency VARCHAR(8) NOT NULL DEFAULT 'USD',
    available_balance NUMERIC(20,6) NOT NULL DEFAULT 0.000000,
    pending_balance NUMERIC(20,6) NOT NULL DEFAULT 0.000000,
    total_withdrawn NUMERIC(20,6) NOT NULL DEFAULT 0.000000,
    row_version BIGINT NOT NULL DEFAULT 1,
    status VARCHAR(16) NOT NULL DEFAULT 'ACTIVE',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_wallet_accounts_pending CHECK (pending_balance >= 0.000000),
    CONSTRAINT ck_wallet_accounts_withdrawn CHECK (total_withdrawn >= 0.000000),
    CONSTRAINT ck_wallet_accounts_row_version CHECK (row_version > 0),
    CONSTRAINT ck_wallet_accounts_status CHECK (status IN ('ACTIVE', 'FROZEN'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_wallet_accounts_user_currency ON wallet_accounts (tenant_id, tenant_user_id, currency);

-- 10. WalletLedger – Sổ cái (lịch sử thay đổi số dư bất biến)
CREATE TABLE IF NOT EXISTS wallet_ledgers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    wallet_account_id UUID NOT NULL REFERENCES wallet_accounts(id),
    type VARCHAR(24) NOT NULL,
    amount NUMERIC(20,6) NOT NULL,
    available_before NUMERIC(20,6) NOT NULL,
    available_after NUMERIC(20,6) NOT NULL,
    pending_before NUMERIC(20,6) NOT NULL,
    pending_after NUMERIC(20,6) NOT NULL,
    reference_type VARCHAR(32) NOT NULL,
    reference_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_wallet_ledgers_amount CHECK (amount >= 0.000000),
    CONSTRAINT ck_wallet_ledgers_type CHECK (type IN (
        'COMMISSION', 'CLAWBACK', 'WITHDRAW_HOLD', 'WITHDRAW_SUCCESS', 'WITHDRAW_REFUND', 'ADJUSTMENT'
    )),
    CONSTRAINT ck_wallet_ledgers_ref_type CHECK (reference_type IN (
        'COMMISSION_TRANSACTION', 'WITHDRAWAL', 'ADMIN'
    ))
);
CREATE INDEX IF NOT EXISTS ix_wallet_ledgers_wallet ON wallet_ledgers (wallet_account_id);
CREATE INDEX IF NOT EXISTS ix_wallet_ledgers_ref ON wallet_ledgers (reference_type, reference_id);

-- 11. UserWallet – Ví crypto nhận tiền (BEP-20)
CREATE TABLE IF NOT EXISTS user_wallets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    network VARCHAR(16) NOT NULL DEFAULT 'BEP20',
    wallet_address VARCHAR(42) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'PENDING_OTP',
    verified_at TIMESTAMPTZ,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_user_wallets_network CHECK (network = 'BEP20'),
    CONSTRAINT ck_user_wallets_status CHECK (status IN ('PENDING_OTP', 'ACTIVE', 'DISABLED'))
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_user_wallets_address ON user_wallets (tenant_id, tenant_user_id, network, LOWER(wallet_address));
CREATE UNIQUE INDEX IF NOT EXISTS ux_user_wallets_single_default ON user_wallets (tenant_id, tenant_user_id) WHERE is_default = TRUE AND status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS ix_user_wallets_user ON user_wallets (tenant_user_id);

-- 12. WalletOtp – Mã OTP xác thực ví (hạn 15 phút, tối đa 5 lần sai)
CREATE TABLE IF NOT EXISTS wallet_otps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_wallet_id UUID NOT NULL REFERENCES user_wallets(id),
    otp_hash VARCHAR(255) NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    failed_attempts INT NOT NULL DEFAULT 0,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ix_wallet_otps_wallet ON wallet_otps (user_wallet_id);

-- 13. Withdrawals – Lệnh rút tiền USDT (BEP-20)
CREATE TABLE IF NOT EXISTS withdrawals (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    wallet_account_id UUID NOT NULL REFERENCES wallet_accounts(id),
    user_wallet_id UUID NOT NULL REFERENCES user_wallets(id),
    amount NUMERIC(20,6) NOT NULL,
    fee NUMERIC(20,6) NOT NULL DEFAULT 0.200000,
    receive_amount NUMERIC(20,6) NOT NULL,
    network VARCHAR(16) NOT NULL DEFAULT 'BEP20',
    wallet_address VARCHAR(42) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'PENDING',
    tx_hash VARCHAR(66),
    idempotency_key VARCHAR(64) NOT NULL,
    requested_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    broadcast_at TIMESTAMPTZ,
    confirmed_block BIGINT,
    completed_at TIMESTAMPTZ,
    failure_reason VARCHAR(500),
    reviewed_by UUID REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_withdrawals_status CHECK (status IN ('PENDING', 'BROADCAST', 'CONFIRMED', 'FAILED', 'NEEDS_REVIEW')),
    CONSTRAINT ck_withdrawals_amount CHECK (amount >= 10.000000),
    CONSTRAINT ck_withdrawals_fee CHECK (fee >= 0.000000),
    CONSTRAINT ck_withdrawals_receive CHECK (receive_amount > 0.000000)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_withdrawals_tenant_idempotency ON withdrawals (tenant_id, idempotency_key);
CREATE INDEX IF NOT EXISTS ix_withdrawals_user ON withdrawals (tenant_user_id);
CREATE INDEX IF NOT EXISTS ix_withdrawals_status ON withdrawals (status);

-- 14. OutboxMessage – Transactional Outbox
CREATE TABLE IF NOT EXISTS outbox_messages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service VARCHAR(64) NOT NULL,
    topic VARCHAR(120) NOT NULL,
    key VARCHAR(120) NOT NULL,
    payload BYTEA NOT NULL,
    status VARCHAR(24) NOT NULL DEFAULT 'PENDING',
    retry_count INT NOT NULL DEFAULT 0,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS ix_outbox_messages_fetch ON outbox_messages (service, status, created_at);

-- 15. BrokerClients – Thông tin khách hàng do broker cung cấp (docs/business/broker-data-contract.md)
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

-- 16. BrokerStatements – Lịch sử báo cáo/đối soát từ broker theo ngày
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

-- 17. PayoutTransactions – Quản lý trạng thái lệnh rút trên blockchain BSC (EVM BEP-20)
CREATE TABLE IF NOT EXISTS payout_transactions (
    withdrawal_id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    tenant_user_id UUID NOT NULL,
    recipient_email VARCHAR(255),
    to_address VARCHAR(42) NOT NULL,
    amount NUMERIC(28,6) NOT NULL DEFAULT 0,
    fee NUMERIC(28,6) NOT NULL DEFAULT 0,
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

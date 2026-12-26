-- Identity checks and support tickets. New tables only.
-- A member without a kyc_profiles row has never submitted; identity fields and documents use the DATA_ENCRYPTION_KEY cipher.
CREATE TABLE IF NOT EXISTS kyc_profiles (
    tenant_user_id UUID PRIMARY KEY REFERENCES tenant_users(id),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    status VARCHAR(16) NOT NULL CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED')),
    full_name_enc TEXT NOT NULL,
    birth_date_enc TEXT NOT NULL,
    country CHAR(2) NOT NULL,
    id_type VARCHAR(16) NOT NULL CHECK (id_type IN ('NATIONAL_ID', 'PASSPORT', 'DRIVER_LICENSE')),
    id_number_enc TEXT NOT NULL,
    submitted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    reviewed_by UUID REFERENCES admins(id),
    reviewed_at TIMESTAMPTZ,
    reject_reason VARCHAR(500) NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS ix_kyc_profiles_queue ON kyc_profiles (status, submitted_at);
CREATE TABLE IF NOT EXISTS kyc_documents (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_user_id UUID NOT NULL REFERENCES kyc_profiles(tenant_user_id) ON DELETE CASCADE,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('ID_FRONT', 'ID_BACK', 'SELFIE')),
    mime VARCHAR(32) NOT NULL CHECK (mime IN ('image/jpeg', 'image/png')),
    data_enc TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_user_id, kind)
);
CREATE TABLE IF NOT EXISTS support_tickets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    category VARCHAR(16) NOT NULL CHECK (category IN ('WITHDRAWAL', 'COMMISSION', 'ACCOUNT', 'OTHER')),
    subject VARCHAR(150) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'ANSWERED', 'CLOSED')),
    reference VARCHAR(120) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    closed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS ix_support_tickets_member ON support_tickets (tenant_user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS ix_support_tickets_queue ON support_tickets (status, updated_at);
CREATE TABLE IF NOT EXISTS support_messages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_id UUID NOT NULL REFERENCES support_tickets(id),
    -- NULL when the member wrote it
    admin_id UUID REFERENCES admins(id),
    body VARCHAR(4000) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ix_support_messages_ticket ON support_messages (ticket_id, created_at);

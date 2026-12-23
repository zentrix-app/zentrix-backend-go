-- Email content, sender and history managed from the admin console. New tables only: nothing live is locked.
-- A template without a row uses the defaults in code; a NULL content keeps the default text.
CREATE TABLE IF NOT EXISTS email_templates (
    key VARCHAR(32) PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    content JSONB,
    updated_by UUID REFERENCES admins(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- One row at most; an empty value falls back to the server's own sender.
CREATE TABLE IF NOT EXISTS email_settings (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    from_name VARCHAR(64) NOT NULL DEFAULT '',
    from_email VARCHAR(254) NOT NULL DEFAULT '',
    updated_by UUID REFERENCES admins(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- One row per attempt. Codes are masked in subject, and payload stays NULL for emails that carry one.
CREATE TABLE IF NOT EXISTS email_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    template_key VARCHAR(32) NOT NULL,
    recipient VARCHAR(254) NOT NULL,
    from_email VARCHAR(254) NOT NULL DEFAULT '',
    subject VARCHAR(300) NOT NULL,
    status VARCHAR(16) NOT NULL CHECK (status IN ('SENT', 'FAILED', 'SKIPPED')),
    error VARCHAR(500) NOT NULL DEFAULT '',
    is_test BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB,
    resent_from UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ix_email_logs_created ON email_logs (created_at DESC, id);

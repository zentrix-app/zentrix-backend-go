-- Admin profile and session revocation. sessions_revoked_at: admin tokens issued up to this second are refused.
-- Existing admins keep access to every tenant; new ones must be granted it.
ALTER TABLE admins
    ADD COLUMN name VARCHAR(120),
    ADD COLUMN sessions_revoked_at TIMESTAMPTZ,
    ADD COLUMN all_tenants BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE admins ALTER COLUMN all_tenants SET DEFAULT FALSE;

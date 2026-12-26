-- contact_email is the verified email this broker's SSO reports now; users.email stays the shared sign-in identity.
ALTER TABLE tenant_users
    ADD COLUMN contact_email VARCHAR(255),
    ADD COLUMN status_reason VARCHAR(500),
    ADD COLUMN status_changed_at TIMESTAMPTZ,
    ADD COLUMN status_changed_by UUID;

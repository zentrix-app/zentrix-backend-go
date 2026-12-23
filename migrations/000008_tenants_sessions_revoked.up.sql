-- Member refresh tokens issued up to this second are refused; set when the SSO issuer or client id changes.
ALTER TABLE tenants ADD COLUMN sessions_revoked_at TIMESTAMPTZ;

-- Name supplied by this tenant's own SSO provider; users.name is shared by every tenant of the same person.
-- Existing rows are filled in 000021.
ALTER TABLE tenant_users ADD COLUMN display_name VARCHAR(200);

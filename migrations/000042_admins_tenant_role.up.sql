-- TENANT is a broker's own read-only account, always limited to admin_tenant_scopes.
ALTER TABLE admins
    DROP CONSTRAINT ck_admins_role,
    ADD CONSTRAINT ck_admins_role CHECK (role IN ('SUPER_ADMIN', 'OPERATOR', 'TENANT')),
    ADD CONSTRAINT ck_admins_tenant_scope CHECK (role <> 'TENANT' OR NOT all_tenants);

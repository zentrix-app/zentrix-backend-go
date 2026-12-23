-- tenant_users is the only live table locked.
ALTER TABLE wallet_adjustments ADD CONSTRAINT wallet_adjustments_tenant_user_id_fkey FOREIGN KEY (tenant_user_id) REFERENCES tenant_users(id);

-- Foreign keys from the new, still unused tables; admins is the only live table locked.
ALTER TABLE wallet_adjustments ADD CONSTRAINT wallet_adjustments_created_by_fkey FOREIGN KEY (created_by) REFERENCES admins(id);
ALTER TABLE admin_tenant_scopes ADD CONSTRAINT admin_tenant_scopes_admin_id_fkey FOREIGN KEY (admin_id) REFERENCES admins(id) ON DELETE CASCADE;
ALTER TABLE admin_audit_logs ADD CONSTRAINT admin_audit_logs_admin_id_fkey FOREIGN KEY (admin_id) REFERENCES admins(id);
ALTER TABLE broker_connections ADD CONSTRAINT broker_connections_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES admins(id);
ALTER TABLE invoice_payments ADD CONSTRAINT invoice_payments_recorded_by_fkey FOREIGN KEY (recorded_by) REFERENCES admins(id);
ALTER TABLE feature_flags ADD CONSTRAINT feature_flags_updated_by_fkey FOREIGN KEY (updated_by) REFERENCES admins(id);

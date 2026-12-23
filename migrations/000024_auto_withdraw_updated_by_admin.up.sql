-- The admin who last changed the setting; NULL when the member did.
ALTER TABLE auto_withdraw_configs ADD COLUMN IF NOT EXISTS updated_by_admin UUID;

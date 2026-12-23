-- wallet_accounts is the only live table locked.
ALTER TABLE wallet_adjustments ADD CONSTRAINT wallet_adjustments_wallet_account_id_fkey FOREIGN KEY (wallet_account_id) REFERENCES wallet_accounts(id);

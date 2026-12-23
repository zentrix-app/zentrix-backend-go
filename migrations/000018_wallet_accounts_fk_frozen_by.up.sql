-- Locks wallet_accounts, then admins; nothing in the server writes an admin and then a wallet. Checked in 000020.
ALTER TABLE wallet_accounts ADD CONSTRAINT wallet_accounts_frozen_by_fkey FOREIGN KEY (frozen_by) REFERENCES admins(id) NOT VALID;

-- VALIDATE scans the table without blocking reads or writes.
ALTER TABLE wallet_accounts VALIDATE CONSTRAINT wallet_accounts_frozen_by_fkey;

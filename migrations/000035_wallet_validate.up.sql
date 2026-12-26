-- VALIDATE scans the tables without blocking reads or writes.
ALTER TABLE wallet_accounts VALIDATE CONSTRAINT ck_wallet_accounts_held;
ALTER TABLE wallet_ledgers VALIDATE CONSTRAINT ck_wallet_ledgers_type;
ALTER TABLE wallet_ledgers VALIDATE CONSTRAINT ck_wallet_ledgers_ref_type;

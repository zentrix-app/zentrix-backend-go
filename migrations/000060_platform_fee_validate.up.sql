-- VALIDATE scans the table without blocking reads or writes.
ALTER TABLE transactions VALIDATE CONSTRAINT ck_transactions_platform_fee;

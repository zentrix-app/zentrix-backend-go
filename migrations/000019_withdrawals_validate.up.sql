-- VALIDATE scans the table without blocking reads or writes.
ALTER TABLE withdrawals
    VALIDATE CONSTRAINT ck_withdrawals_status,
    VALIDATE CONSTRAINT ck_withdrawals_source,
    VALIDATE CONSTRAINT withdrawals_approved_by_fkey;

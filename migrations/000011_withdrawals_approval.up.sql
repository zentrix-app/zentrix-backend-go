-- Withdrawal approval: PENDING_APPROVAL means held in the ledger but never handed to payout-svc.
-- Existing rows are checked in 000019; the foreign key of approved_by follows in 000017.
ALTER TABLE withdrawals
    ADD COLUMN approved_by UUID,
    ADD COLUMN approved_at TIMESTAMPTZ,
    ADD COLUMN source VARCHAR(8) NOT NULL DEFAULT 'MANUAL',
    DROP CONSTRAINT ck_withdrawals_status,
    ADD CONSTRAINT ck_withdrawals_status
        CHECK (status IN ('PENDING', 'PENDING_APPROVAL', 'BROADCAST', 'CONFIRMED', 'FAILED', 'NEEDS_REVIEW')) NOT VALID,
    ADD CONSTRAINT ck_withdrawals_source CHECK (source IN ('MANUAL', 'AUTO')) NOT VALID;

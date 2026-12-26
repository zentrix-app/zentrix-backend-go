-- held_before/held_after stay 0 on older rows; the checks are validated in 000035.
ALTER TABLE wallet_ledgers
    ADD COLUMN held_before NUMERIC(20,6) NOT NULL DEFAULT 0,
    ADD COLUMN held_after NUMERIC(20,6) NOT NULL DEFAULT 0,
    DROP CONSTRAINT ck_wallet_ledgers_type,
    ADD CONSTRAINT ck_wallet_ledgers_type CHECK (type IN (
        'COMMISSION', 'COMMISSION_RELEASE', 'CLAWBACK', 'WITHDRAW_HOLD', 'WITHDRAW_SUCCESS', 'WITHDRAW_REFUND', 'ADJUSTMENT'
    )) NOT VALID,
    DROP CONSTRAINT ck_wallet_ledgers_ref_type,
    ADD CONSTRAINT ck_wallet_ledgers_ref_type CHECK (reference_type IN (
        'COMMISSION_TRANSACTION', 'WITHDRAWAL', 'ADMIN', 'SETTLEMENT'
    )) NOT VALID;

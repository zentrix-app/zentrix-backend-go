-- settlement_id is NULL until a broker settlement takes the transaction. clawback_reason is the broker's reason code.
ALTER TABLE transactions
    ADD COLUMN settlement_id UUID,
    ADD COLUMN clawback_reason VARCHAR(32);

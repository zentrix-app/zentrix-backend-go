-- A QUEUED payout is unsigned and waits for vault funds or the next daily limit.
ALTER TABLE payout_transactions
    ADD COLUMN queued_since TIMESTAMPTZ,
    ADD COLUMN next_attempt_at TIMESTAMPTZ,
    ADD COLUMN queue_reason VARCHAR(40);

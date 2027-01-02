-- Why the node did not accept the signed transfer: NO_GAS, REJECTED, or UNKNOWN when it gave no answer. NULL when it was accepted.
ALTER TABLE payout_transactions
    ADD COLUMN send_error VARCHAR(20) CHECK (send_error IN ('NO_GAS', 'REJECTED', 'UNKNOWN'));

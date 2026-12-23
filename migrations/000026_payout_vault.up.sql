-- The vault and chain a transfer was signed for, stored with its hash. NULL on rows signed before these columns.
ALTER TABLE payout_transactions
    ADD COLUMN IF NOT EXISTS vault_address VARCHAR(42),
    ADD COLUMN IF NOT EXISTS chain_id BIGINT;

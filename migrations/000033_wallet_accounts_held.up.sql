-- Commission waiting for the broker's payment. It always equals the member's commission_transactions with held = TRUE.
-- The default keeps the previous server version correct: it credits available_balance and leaves held at 0.
ALTER TABLE wallet_accounts
    ADD COLUMN held_balance NUMERIC(20,6) NOT NULL DEFAULT 0,
    ADD CONSTRAINT ck_wallet_accounts_held CHECK (held_balance >= 0) NOT VALID;

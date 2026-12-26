-- Withdrawals to the address are refused before usable_at; NULL means usable as soon as it is ACTIVE.
ALTER TABLE user_wallets ADD COLUMN usable_at TIMESTAMPTZ;

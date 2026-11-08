-- Gross amount and fee of the withdrawal, so the payout receipt shows real values.
ALTER TABLE payout_transactions ADD COLUMN IF NOT EXISTS amount NUMERIC(28,6) NOT NULL DEFAULT 0;
ALTER TABLE payout_transactions ADD COLUMN IF NOT EXISTS fee NUMERIC(28,6) NOT NULL DEFAULT 0;
-- Payouts created before this migration take the values from their withdrawal.
UPDATE payout_transactions p
SET amount = w.amount, fee = w.fee
FROM withdrawals w
WHERE w.id = p.withdrawal_id AND p.amount = 0;

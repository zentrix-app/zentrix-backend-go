-- The deadline signed into the transfer: the vault refuses it in any later block. NULL on rows signed before this column.
ALTER TABLE payout_transactions ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

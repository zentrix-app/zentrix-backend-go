-- TRUE while the amount sits in held_balance. Rows from before this column were credited to available_balance directly.
ALTER TABLE commission_transactions ADD COLUMN held BOOLEAN NOT NULL DEFAULT FALSE;

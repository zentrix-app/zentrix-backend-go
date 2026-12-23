-- The admin who created the withdrawal or whose auto-withdraw setting did; NULL when the member did it.
ALTER TABLE withdrawals ADD COLUMN IF NOT EXISTS requested_by_admin UUID;

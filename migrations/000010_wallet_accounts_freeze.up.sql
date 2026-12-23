-- Wallet freeze; the foreign key of frozen_by follows in 000018.
ALTER TABLE wallet_accounts
    ADD COLUMN frozen_reason VARCHAR(500),
    ADD COLUMN frozen_at TIMESTAMPTZ,
    ADD COLUMN frozen_by UUID;

-- Auto-withdraw run state; its index follows in 000022.
ALTER TABLE auto_withdraw_configs
    ADD COLUMN last_attempt_at TIMESTAMPTZ,
    ADD COLUMN last_error VARCHAR(500);

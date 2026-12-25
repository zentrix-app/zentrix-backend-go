-- Credit brought in from earlier settlements the broker overpaid, because clawbacks lowered them after the payment.
-- Free credit of a tenant = SUM(paid + carried_usd - expected) over RELEASED settlements - SUM(carried_usd) over all of them.
ALTER TABLE broker_settlements
    ADD COLUMN carried_usd NUMERIC(20,6) NOT NULL DEFAULT 0 CHECK (carried_usd >= 0);

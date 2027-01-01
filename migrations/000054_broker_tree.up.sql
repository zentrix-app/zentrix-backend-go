-- The broker's own F0/F1/F2 tree. broker-svc writes these columns; wallet-svc applies the rows with tier_pending.
-- tier NULL: the broker never said where this client stands. tier_problem: why a pending row could not be applied yet.
ALTER TABLE broker_clients
    ADD COLUMN display_name VARCHAR(200),
    ADD COLUMN tier VARCHAR(4) CHECK (tier IN ('F0', 'F1', 'F2')),
    ADD COLUMN parent_client_id VARCHAR(100),
    ADD COLUMN tier_since TIMESTAMPTZ,
    ADD COLUMN tier_reported_at TIMESTAMPTZ,
    ADD COLUMN tier_pending BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN tier_problem VARCHAR(40);
-- Read before every trade.
CREATE INDEX IF NOT EXISTS ix_broker_clients_pending ON broker_clients (tenant_id, tier_problem) WHERE tier_pending;
CREATE INDEX IF NOT EXISTS ix_broker_clients_parent ON broker_clients (tenant_id, parent_client_id) WHERE parent_client_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_broker_clients_f0 ON broker_clients (tenant_id) WHERE tier = 'F0';
-- NULL: the broker changed the tree, not an admin.
ALTER TABLE tree_history ALTER COLUMN changed_by DROP NOT NULL;

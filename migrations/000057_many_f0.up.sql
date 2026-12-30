-- migrate:no-transaction
-- A broker has any number of F0s, each with a tree of his own.
DROP INDEX IF EXISTS ux_tenant_users_one_f0;
-- migrate:next
CREATE INDEX IF NOT EXISTS ix_tenant_users_f0 ON tenant_users (tenant_id) WHERE role = 'F0';
-- migrate:next
-- Both served the search for the single F0.
DROP INDEX IF EXISTS ix_tree_history_f0;
-- migrate:next
DROP INDEX IF EXISTS ix_broker_clients_f0;
-- migrate:next
CREATE INDEX IF NOT EXISTS ix_tree_history_parent ON tree_history (parent_tenant_user_id, effective_to) WHERE parent_tenant_user_id IS NOT NULL;
-- migrate:next
-- The F0 a trade was split under. NULL: the trade is PENDING, its trader has no place in the tree yet. A recall repeats its trade's.
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS f0_tenant_user_id UUID REFERENCES tenant_users(id);
-- migrate:next
-- Whom the split paid, else the deal it used, else the only F0 there could be.
UPDATE transactions t SET f0_tenant_user_id = COALESCE(
    (SELECT beneficiary_tenant_user_id FROM commission_transactions WHERE transaction_id = t.id AND role = 'F0' LIMIT 1),
    (SELECT r1.parent_tenant_user_id FROM commission_transactions ct JOIN commission_agreements r1 ON r1.id = ct.r1_agreement_id
     WHERE ct.transaction_id = t.id LIMIT 1),
    (SELECT f0_tenant_user_id FROM transactions WHERE id = t.original_transaction_id),
    (SELECT id FROM tenant_users WHERE tenant_id = t.tenant_id AND role = 'F0' ORDER BY created_at, id LIMIT 1))
WHERE t.f0_tenant_user_id IS NULL AND t.status = 'PROCESSED';
-- migrate:next
-- An F2 right below an F0 stands there now instead of having no upline: the next sync places him.
UPDATE broker_clients bc SET tier_pending = TRUE, tier_problem = NULL
FROM tenant_users f0
WHERE f0.tenant_id = bc.tenant_id AND f0.role = 'F0' AND bc.tier = 'F2' AND bc.parent_client_id = f0.external_user_uuid;
-- migrate:next
-- The reasons of a single F0 are gone; whatever waited for one is tried again.
UPDATE broker_clients SET tier_problem = NULL WHERE tier_pending AND tier_problem IS NOT NULL;
-- migrate:next
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_f0;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_transactions_f0 ON transactions (f0_tenant_user_id, close_time) WHERE f0_tenant_user_id IS NOT NULL;
-- migrate:next
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_waiting;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_transactions_waiting ON transactions (tenant_id, close_time, id) WHERE status = 'PENDING';

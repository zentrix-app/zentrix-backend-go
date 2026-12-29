-- migrate:no-transaction
-- Whom the split named: the F1's share, else the deals on the other shares, else the tree at close time.
UPDATE transactions t SET f1_tenant_user_id = COALESCE(
    (SELECT beneficiary_tenant_user_id FROM commission_transactions WHERE transaction_id = t.id AND role = 'F1' LIMIT 1),
    (SELECT COALESCE(r1.child_tenant_user_id, r2.parent_tenant_user_id)
     FROM commission_transactions ct
     LEFT JOIN commission_agreements r1 ON r1.id = ct.r1_agreement_id
     LEFT JOIN commission_agreements r2 ON r2.id = ct.r2_agreement_id
     WHERE ct.transaction_id = t.id LIMIT 1),
    (SELECT CASE COALESCE(h.role, tu.role)
                WHEN 'F1' THEN tu.id
                WHEN 'F2' THEN CASE WHEN h.id IS NULL THEN tu.parent_tenant_user_id ELSE h.parent_tenant_user_id END
            END
     FROM tenant_users tu
     LEFT JOIN LATERAL (
         SELECT id, role, parent_tenant_user_id, effective_from FROM tree_history
         WHERE tenant_user_id = tu.id AND effective_to > t.close_time AND date_trunc('second', effective_from) <= t.close_time
         ORDER BY effective_to LIMIT 1
     ) h ON TRUE
     WHERE tu.id = t.tenant_user_id
       AND date_trunc('second', CASE WHEN h.id IS NULL THEN tu.linked_at ELSE h.effective_from END) <= t.close_time)
)
WHERE t.type = 'TRADE' AND t.rebate_usd > 0 AND t.f1_tenant_user_id IS NULL;
-- migrate:next
UPDATE transactions c SET f1_tenant_user_id = t.f1_tenant_user_id
FROM transactions t
WHERE c.type = 'CLAWBACK' AND t.id = c.original_transaction_id AND t.f1_tenant_user_id IS NOT NULL AND c.f1_tenant_user_id IS NULL;
-- migrate:next
-- An interrupted concurrent build leaves an invalid index behind, so every run starts by dropping it.
DROP INDEX CONCURRENTLY IF EXISTS ix_transactions_f1;
-- migrate:next
CREATE INDEX CONCURRENTLY ix_transactions_f1 ON transactions (f1_tenant_user_id) WHERE f1_tenant_user_id IS NOT NULL;

-- =============================================================================
-- Zentrix: Idempotent Role & Agreement Seed for `sim` Staging Accounts
--
-- Non-destructive: contains NO DELETE statements and only touches `@sim.local`
-- users inside tenant_id = '00000000-0000-0000-0000-000000005101'.
-- Prerequisite: `minh@sim.local` and `lan@sim.local` have already logged in
-- once via broker-sim OIDC so their `users` and `tenant_users` rows exist.
-- =============================================================================

BEGIN;

DO $$
DECLARE
    v_tenant_id uuid := '00000000-0000-0000-0000-000000005101';
    v_f0_id     uuid;
    v_f1_id     uuid;
BEGIN
    SELECT tu.id INTO v_f0_id
    FROM tenant_users tu
    JOIN users u ON u.id = tu.user_id
    WHERE tu.tenant_id = v_tenant_id AND LOWER(u.email) = 'minh@sim.local'
    LIMIT 1;

    SELECT tu.id INTO v_f1_id
    FROM tenant_users tu
    JOIN users u ON u.id = tu.user_id
    WHERE tu.tenant_id = v_tenant_id AND LOWER(u.email) = 'lan@sim.local'
    LIMIT 1;

    IF v_f0_id IS NULL OR v_f1_id IS NULL THEN
        RAISE EXCEPTION 'minh@sim.local or lan@sim.local not found in tenant %; log in via OIDC first', v_tenant_id;
    END IF;

    -- Promote minh@sim.local -> F0
    UPDATE tenant_users
    SET role = 'F0',
        referral_code = 'MINHF0',
        parent_tenant_user_id = NULL,
        tree_path = v_f0_id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    WHERE id = v_f0_id;

    -- Promote lan@sim.local -> F1 under F0
    UPDATE tenant_users
    SET role = 'F1',
        referral_code = 'LANF1',
        parent_tenant_user_id = v_f0_id,
        tree_path = v_f0_id::text || '/' || v_f1_id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    WHERE id = v_f1_id;

    -- Attach remaining @sim.local F2 traders under F1
    UPDATE tenant_users tu
    SET role = 'F2',
        referral_code = NULL,
        parent_tenant_user_id = v_f1_id,
        tree_path = v_f0_id::text || '/' || v_f1_id::text || '/' || tu.id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    FROM users u
    WHERE tu.user_id = u.id
      AND tu.tenant_id = v_tenant_id
      AND LOWER(u.email) LIKE '%@sim.local'
      AND tu.id NOT IN (v_f0_id, v_f1_id);

    -- Ensure active R1 (70.00%) between F0 -> F1
    IF NOT EXISTS (
        SELECT 1 FROM commission_agreements
        WHERE tenant_id = v_tenant_id
          AND parent_tenant_user_id = v_f0_id
          AND child_tenant_user_id = v_f1_id
          AND effective_to IS NULL
    ) THEN
        INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
        VALUES (v_tenant_id, v_f0_id, v_f1_id, 70.00, NOW() - INTERVAL '1 day', v_f0_id);
    END IF;

    -- Ensure active R2 (40.00%) for F1 -> F2 downlines
    IF NOT EXISTS (
        SELECT 1 FROM commission_agreements
        WHERE tenant_id = v_tenant_id
          AND parent_tenant_user_id = v_f1_id
          AND child_tenant_user_id IS NULL
          AND effective_to IS NULL
    ) THEN
        INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
        VALUES (v_tenant_id, v_f1_id, NULL, 40.00, NOW() - INTERVAL '1 day', v_f1_id);
    END IF;
END $$;

COMMIT;

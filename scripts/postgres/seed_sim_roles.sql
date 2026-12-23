-- =============================================================================
-- Zentrix: Idempotent Role & Agreement Seed for `sim` Staging Accounts
--
-- Non-destructive: contains NO DELETE statements and only touches the broker-sim
-- clients inside tenant_id = '00000000-0000-0000-0000-000000005101'.
-- Also moves accounts created with old @sim.local emails to real inboxes: auth-svc
-- keeps the email of the first login, so changing it in broker-sim is not enough.
-- Prerequisite: `sim-minh` and `sim-lan` have already logged in once via
-- broker-sim OIDC so their `users` and `tenant_users` rows exist.
-- =============================================================================

BEGIN;

DO $$
DECLARE
    v_tenant_id uuid := '00000000-0000-0000-0000-000000005101';
    v_f0_id     uuid;
    v_f1_id     uuid;
BEGIN
    SELECT id INTO v_f0_id FROM tenant_users
    WHERE tenant_id = v_tenant_id AND external_user_uuid = 'sim-minh';

    SELECT id INTO v_f1_id FROM tenant_users
    WHERE tenant_id = v_tenant_id AND external_user_uuid = 'sim-lan';

    IF v_f0_id IS NULL OR v_f1_id IS NULL THEN
        RAISE EXCEPTION 'sim-minh or sim-lan not found in tenant %; log in via OIDC first', v_tenant_id;
    END IF;

    -- Real inboxes, name = the part before @; fails on ux_users_email if another user already owns the address
    UPDATE users u
    SET email = m.email,
        name = split_part(m.email, '@', 1),
        email_verified = TRUE
    FROM (VALUES
        ('sim-minh', 'vanthang23032001@gmail.com'),
        ('sim-lan',  'lqdat57@gmail.com'),
        ('sim-hung', 'tramon110101@gmail.com'),
        ('sim-mai',  'vanthang231101@gmail.com')
    ) AS m(client_id, email)
    JOIN tenant_users tu ON tu.tenant_id = v_tenant_id AND tu.external_user_uuid = m.client_id
    WHERE u.id = tu.user_id;

    UPDATE tenant_users tu
    SET display_name = split_part(u.email, '@', 1)
    FROM users u
    WHERE u.id = tu.user_id
      AND tu.tenant_id = v_tenant_id
      AND tu.external_user_uuid IN ('sim-minh', 'sim-lan', 'sim-hung', 'sim-mai');

    -- Promote sim-minh -> F0
    UPDATE tenant_users
    SET role = 'F0',
        referral_code = 'MINHF0',
        parent_tenant_user_id = NULL,
        tree_path = v_f0_id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    WHERE id = v_f0_id;

    -- Promote sim-lan -> F1 under F0
    UPDATE tenant_users
    SET role = 'F1',
        referral_code = 'LANF1',
        parent_tenant_user_id = v_f0_id,
        tree_path = v_f0_id::text || '/' || v_f1_id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    WHERE id = v_f1_id;

    -- Attach sim-hung and sim-mai as F2 traders under F1
    UPDATE tenant_users tu
    SET role = 'F2',
        referral_code = NULL,
        parent_tenant_user_id = v_f1_id,
        tree_path = v_f0_id::text || '/' || v_f1_id::text || '/' || tu.id::text,
        linked_at = COALESCE(linked_at, NOW()),
        updated_at = NOW()
    WHERE tu.tenant_id = v_tenant_id
      AND tu.external_user_uuid IN ('sim-hung', 'sim-mai');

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

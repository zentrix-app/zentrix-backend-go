-- =============================================================================
-- Zentrix: Scoped Teardown for Temporary `sim` Seed Data (Staging / Sandbox)
--
-- Safe to run on shared databases: every DELETE is strictly scoped to
--   tenant_id = '00000000-0000-0000-0000-000000005101' (code = 'sim')
-- and the seeded broker-sim users (see section 4) who have no other tenant memberships.
--
-- Before running in Staging:
--   1. Take a pg_dump snapshot.
--   2. Stop or disconnect `zentrix-broker-sim` webhooks so new events do not
--      arrive mid-teardown.
-- =============================================================================

BEGIN;

-- 1. Notification & payout / withdrawal child tables
DELETE FROM user_notifications
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM payout_transactions
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM wallet_ledgers
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM auto_withdraw_configs
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM withdrawals
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM wallet_otps
WHERE user_wallet_id IN (
    SELECT id FROM user_wallets
    WHERE tenant_id = '00000000-0000-0000-0000-000000005101'
);

DELETE FROM user_wallets
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

-- 2. Commission, trade, statement, agreement, trading-account & wallet tables
-- Prevent concurrent webhook writes from inserting between child/parent deletes
LOCK TABLE commission_transactions, transactions IN SHARE ROW EXCLUSIVE MODE;

DELETE FROM commission_transactions
WHERE tenant_id = '00000000-0000-0000-0000-000000005101'
   OR transaction_id IN (
       SELECT id FROM transactions
       WHERE tenant_id = '00000000-0000-0000-0000-000000005101'
   );

DELETE FROM transactions
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM broker_statements
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM commission_agreements
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM trading_accounts
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM wallet_accounts
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM broker_clients
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

-- 3. Outbox rows emitted for the `sim` tenant
DELETE FROM outbox_messages
WHERE convert_from(payload, 'UTF8') LIKE '%00000000-0000-0000-0000-000000005101%';

-- 4. Memberships & orphaned broker-sim users, including clients who never signed in
DELETE FROM tree_history
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM tenant_users
WHERE tenant_id = '00000000-0000-0000-0000-000000005101';

DELETE FROM users u
WHERE (u.email LIKE '%@sim.local' OR u.email LIKE '%@unclaimed.invalid' OR LOWER(u.email) IN (
      'vanthang23032001@gmail.com', 'lqdat57@gmail.com',
      'tramon110101@gmail.com', 'vanthang231101@gmail.com'
  ))
  AND NOT EXISTS (
      SELECT 1 FROM tenant_users tu WHERE tu.user_id = u.id
  );

-- Optional: uncomment to also remove the `sim` tenant definition itself
-- DELETE FROM tenants WHERE id = '00000000-0000-0000-0000-000000005101';

COMMIT;

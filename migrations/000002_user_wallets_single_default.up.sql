-- At most one ACTIVE default payout wallet per tenant user.
-- Existing duplicates keep the most recently updated one (what FindActiveDefault returns).
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY tenant_id, tenant_user_id
               ORDER BY updated_at DESC, id
           ) AS rn
    FROM user_wallets
    WHERE is_default = TRUE AND status = 'ACTIVE'
)
UPDATE user_wallets uw
SET is_default = FALSE
FROM ranked
WHERE uw.id = ranked.id
  AND ranked.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS ux_user_wallets_single_default
    ON user_wallets (tenant_id, tenant_user_id)
    WHERE is_default = TRUE AND status = 'ACTIVE';

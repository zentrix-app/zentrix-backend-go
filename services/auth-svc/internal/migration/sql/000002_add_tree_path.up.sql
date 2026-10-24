-- Add tree_path column to tenant_users to support fast O(1) multi-level ancestor
-- lookup for commission calculations (Materialized Path pattern, e.g. /root_id/parent_id/user_id/).
ALTER TABLE tenant_users
    ADD COLUMN IF NOT EXISTS tree_path VARCHAR(500) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS ix_tenant_users_tree_path
    ON tenant_users (tenant_id, tree_path) WHERE NOT is_deleted;

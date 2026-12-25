-- Past positions in the tree. New tables only.
-- A row says who the member's upline was (NULL for an F0) during [effective_from, effective_to); the current position is
-- on tenant_users. A trade is split by the tree at its close_time.
CREATE TABLE IF NOT EXISTS tree_history (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    role VARCHAR(4) NOT NULL CHECK (role IN ('F0', 'F1', 'F2')),
    parent_tenant_user_id UUID REFERENCES tenant_users(id),
    effective_from TIMESTAMPTZ NOT NULL,
    effective_to TIMESTAMPTZ NOT NULL,
    reason VARCHAR(500) NOT NULL,
    changed_by UUID NOT NULL REFERENCES admins(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (effective_to > effective_from)
);
CREATE INDEX IF NOT EXISTS ix_tree_history_member ON tree_history (tenant_user_id, effective_to);
CREATE INDEX IF NOT EXISTS ix_tree_history_f0 ON tree_history (tenant_id, effective_to) WHERE role = 'F0';
-- A member without a row gets every email.
CREATE TABLE IF NOT EXISTS notification_preferences (
    tenant_user_id UUID PRIMARY KEY REFERENCES tenant_users(id),
    email_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

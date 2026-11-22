-- Migration: 000002_user_notifications.up.sql
-- User Notifications Inbox Table

CREATE TABLE IF NOT EXISTS user_notifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id),
    tenant_user_id UUID NOT NULL REFERENCES tenant_users(id),
    topic VARCHAR(64) NOT NULL,
    title VARCHAR(255) NOT NULL,
    message TEXT NOT NULL,
    channel VARCHAR(32) NOT NULL DEFAULT 'IN_APP',
    metadata JSONB DEFAULT '{}',
    status VARCHAR(16) NOT NULL DEFAULT 'UNREAD',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    read_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS ix_user_notifications_user ON user_notifications(tenant_user_id, created_at DESC);

-- Seed initial in-app notifications only if demo tenant and user exist
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM tenants WHERE id = '00000000-0000-0000-0000-000000005101'
    ) AND EXISTS (
        SELECT 1 FROM tenant_users WHERE id = '10000000-0000-0000-0000-000000000001'
    ) THEN
        INSERT INTO user_notifications (tenant_id, tenant_user_id, topic, title, message, channel, metadata, status, created_at)
        VALUES 
        (
            '00000000-0000-0000-0000-000000005101',
            '10000000-0000-0000-0000-000000000001',
            'system',
            'Hệ thống khởi chạy thành công',
            'Zentrix Affiliate Platform đã kết nối thành công với sàn giao dịch và BSC Testnet.',
            'IN_APP',
            '{"kind": "system"}',
            'READ',
            NOW() - INTERVAL '2 days'
        ),
        (
            '00000000-0000-0000-0000-000000005101',
            '10000000-0000-0000-0000-000000000001',
            'broker.rebate-events',
            'Hoa hồng giao dịch F0 đã được ghi nhận',
            'Bạn vừa nhận được hoa hồng từ các lệnh giao dịch mới trong hệ sinh thái.',
            'IN_APP',
            '{"kind": "commission", "amount": "120.00"}',
            'UNREAD',
            NOW() - INTERVAL '3 hours'
        ),
        (
            '00000000-0000-0000-0000-000000005101',
            '10000000-0000-0000-0000-000000000001',
            'withdrawals-status-updated',
            'Giải ngân On-Chain thành công',
            'Giao dịch rút tiền đã được xác nhận trên Blockchain BSC Testnet qua Smart Contract Vault.',
            'IN_APP',
            '{"kind": "withdrawal", "status": "CONFIRMED"}',
            'UNREAD',
            NOW() - INTERVAL '15 minutes'
        )
        ON CONFLICT DO NOTHING;
    END IF;
END $$;

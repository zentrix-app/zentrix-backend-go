-- Add short-lived lease column to outbox_messages so PublishPending does not hold
-- database transactions or row locks across external RPC/SMTP/Telegram I/O.
ALTER TABLE outbox_messages
    ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS ix_outbox_messages_lease
    ON outbox_messages (service, status, locked_until, created_at)
    WHERE status = 'PENDING';

-- The request that caused the event; retries go on for hours after it ended.
ALTER TABLE partner_webhook_deliveries ADD COLUMN request_id TEXT;

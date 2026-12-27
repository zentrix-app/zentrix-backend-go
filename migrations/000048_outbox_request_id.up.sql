-- The HTTP request that caused the event, so logs of its handlers can be matched to that request.
-- TEXT: a length limit must never be able to fail a withdrawal.
ALTER TABLE outbox_messages ADD COLUMN request_id TEXT;

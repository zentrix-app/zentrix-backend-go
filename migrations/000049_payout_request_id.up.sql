-- The request that asked for the payout; the confirmation poller and the queue run long after it ended.
ALTER TABLE payout_transactions ADD COLUMN request_id TEXT;

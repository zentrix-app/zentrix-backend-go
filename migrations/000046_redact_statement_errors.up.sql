-- Older download errors quoted the statement URL, whose query may carry the broker's API key, and are shown to operators.
UPDATE broker_statements SET error = 'the statement could not be downloaded from the broker'
WHERE status = 'FAILED' AND error LIKE '%://%';

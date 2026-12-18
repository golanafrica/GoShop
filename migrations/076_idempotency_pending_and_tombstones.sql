-- The original constraint rejected the status-zero reservation inserted before a handler.
-- Existing rows are preserved. The v2 middleware rejects legacy, unscoped records.
BEGIN;
ALTER TABLE idempotency_keys DROP CONSTRAINT IF EXISTS valid_response_status;
ALTER TABLE idempotency_keys ADD CONSTRAINT valid_response_status
    CHECK (response_status = 0 OR (response_status >= 100 AND response_status < 600));
COMMENT ON COLUMN idempotency_keys.response_status IS
    '0 = pending/uncertain reservation; HTTP status otherwise. Pending reservations must not be automatically discarded.';
COMMENT ON COLUMN idempotency_keys.endpoint IS
    'Versioned tenant and request-target scope; legacy unscoped records cannot be replayed.';
COMMENT ON COLUMN idempotency_keys.expires_at IS
    'End of response replay window, not permission to reuse or delete a key.';
COMMIT;

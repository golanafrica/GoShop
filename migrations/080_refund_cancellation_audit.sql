-- Cancellation audit. No historical refund status or financial amount is rewritten.
BEGIN;
ALTER TABLE payment_refunds
  ADD COLUMN IF NOT EXISTS cancelled_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS cancelled_by UUID;
COMMENT ON COLUMN payment_refunds.cancelled_by IS
  'Authenticated shop owner who cancelled an unsubmitted intent; NULL for internal or historical cancellation.';
COMMIT;

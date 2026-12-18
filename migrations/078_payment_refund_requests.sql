-- A request is NOT evidence of submission or settlement. Preserve all legacy rows.
BEGIN;

ALTER TABLE payment_refunds
  DROP CONSTRAINT IF EXISTS payment_refunds_status_check,
  ADD CONSTRAINT payment_refunds_status_check CHECK (
    status IN ('requested', 'pending', 'completed', 'failed', 'reconciliation_required', 'cancelled')
  ),
  ADD COLUMN IF NOT EXISTS requested_full BOOLEAN NOT NULL DEFAULT FALSE;

-- Only new intent rows are constrained; historical ambiguous rows remain untouched.
CREATE UNIQUE INDEX IF NOT EXISTS uq_payment_refunds_open_request
  ON payment_refunds (payment_id)
  WHERE status = 'requested';

COMMENT ON COLUMN payment_refunds.requested_full IS
  'True for a new request for the entire remaining balance; used to validate idempotent replays.';
COMMENT ON TABLE payment_refunds IS
  'New requested rows are unsubmitted intents; pending and reconciliation_required may be legacy ambiguous reservations.';

COMMIT;

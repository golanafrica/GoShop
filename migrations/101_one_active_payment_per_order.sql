-- Migration 101: Prevent concurrent duplicate active payments for the same order
-- Scoped to direct order payments (excludes credit installments/down payments and tontine cycles)
BEGIN;

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_one_active_order
    ON payments (order_id)
    WHERE order_id IS NOT NULL
      AND status IN ('pending', 'processing', 'success')
      AND (reference_type IS NULL OR reference_type = 'order');

COMMIT;

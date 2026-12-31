-- Migration 106: Enforce at most one active payment (pending/processing/success) per installment tranche
CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_one_active_installment
ON payments (reference_id)
WHERE reference_type = 'installment'
  AND reference_id IS NOT NULL
  AND status IN ('pending', 'processing', 'success');

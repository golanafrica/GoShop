package payment

import (
	"context"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
)

var _ repository.LegacyRefundRecoveryRepository = (*PaymentRepositoryPostgres)(nil)

// MarkLegacyPendingRefundForReconciliation is a compare-and-set against the
// exact aged snapshot. PostgreSQL rechecks the predicate after a concurrent
// row update. New requested/uncertain claims must use their own evidence path.
func (r *PaymentRepositoryPostgres) MarkLegacyPendingRefundForReconciliation(ctx context.Context, candidate *entity.PaymentRefund, minAgeMinutes int, reason string) (bool, error) {
	if candidate == nil || candidate.ID == uuid.Nil || candidate.PaymentID == uuid.Nil || candidate.ShopID == uuid.Nil ||
		candidate.Status != entity.PaymentRefundPending || candidate.UpdatedAt.IsZero() || candidate.AmountCents <= 0 ||
		minAgeMinutes <= 0 || reason == "" {
		return false, fmt.Errorf("invalid legacy refund recovery candidate")
	}
	res, err := r.execContext(ctx, `
		UPDATE payment_refunds rf
		SET status = 'reconciliation_required',
		    provider_error = COALESCE(NULLIF(rf.provider_error, ''), $10),
		    updated_at = NOW()
		WHERE rf.id = $1 AND rf.payment_id = $2 AND rf.shop_id = $3
		  AND rf.status = 'pending' AND rf.updated_at = $4
		  AND rf.amount_cents = $5 AND rf.idempotency_key = $6
		  AND rf.provider_ref IS NOT DISTINCT FROM $7::text
		  AND rf.provider_error IS NOT DISTINCT FROM $8::text
		  AND rf.updated_at < NOW() - ($9 || ' minutes')::interval
		  AND NOT EXISTS (SELECT 1 FROM refund_payout_dispatch_claims c WHERE c.refund_id = rf.id)
	`, candidate.ID, candidate.PaymentID, candidate.ShopID, candidate.UpdatedAt,
		candidate.AmountCents, candidate.IdempotencyKey, candidate.ProviderRef, candidate.ProviderError, minAgeMinutes, reason)
	if err != nil {
		return false, fmt.Errorf("mark legacy refund for reconciliation: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("legacy refund recovery rows affected: %w", err)
	}
	if n > 1 {
		return false, fmt.Errorf("legacy refund recovery affected %d rows", n)
	}
	return n == 1, nil
}

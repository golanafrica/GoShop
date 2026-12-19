package repository

import (
	"context"

	"Goshop/domain/entity"
)

// LegacyRefundRecoveryRepository is a trusted internal scheduler capability.
// The implementation must compare the aged pending snapshot with current
// persisted facts. False means a stale/ineligible candidate, not a terminal
// outcome or proof that money moved. No reservation may be released.
type LegacyRefundRecoveryRepository interface {
	MarkLegacyPendingRefundForReconciliation(ctx context.Context, candidate *entity.PaymentRefund, minAgeMinutes int, reason string) (bool, error)
}

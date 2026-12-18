package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundDispatchClaimExists = errors.New("refund payout dispatch claim already exists")
var ErrRefundDispatchClaimReview = errors.New("refund payout dispatch claim requires review")
var ErrRefundDispatchUncertain = errors.New("refund payout submission uncertain; reconciliation required")

// Transaction-only, internal sandbox rehearsal capability. Neither operation
// issues a payout. A duplicate claim/fence must not return replay success.
type RefundPayoutDispatchClaimRepository interface {
	CreateRefundPayoutDispatchClaim(ctx context.Context, snapshot entity.RefundPayoutPreflightSnapshot, ownerID uuid.UUID, guarantee entity.RefundPayoutProviderGuarantee) (*entity.RefundPayoutDispatchClaim, error)
	MarkRefundPayoutSubmissionUncertain(ctx context.Context, paymentID, refundID, claimID, ownerID uuid.UUID) (*entity.RefundPayoutDispatchClaim, error)
}

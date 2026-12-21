package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundOwnerRequired = errors.New("refund management requires current shop owner")
var ErrRefundRequestNotFound = errors.New("refund request not found")

// RefundRequestSnapshot is loaded in one read statement so funding inputs
// are not assembled from separate inconsistent database snapshots.
type RefundRequestSnapshot struct {
	Refund entity.PaymentRefund
	PaymentStatus entity.PaymentStatus
	Gross, PreviouslyRefunded, ProviderFees, PaymentCommission int64
	StoredFeeAndCommission bool
	MatchedOrder, OwnHold bool
	PaidPaymentCount, EscrowCount int64
	EscrowStatus entity.EscrowAccountStatus
	EscrowTotal, EscrowReleased, EscrowCommission int64
	MerchantBalance, MerchantHeld, MerchantDebt int64
	MerchantFrozen bool
	PrincipalReserved, PrincipalEscrowReserved, PrincipalMerchantReserved int64
	PayoutLocalReference string
	FaultApproved bool
	FaultOutgoingFeeCap int64
	PrincipalFeeReserved int64
	PrincipalFaultApproved bool
	PrincipalEscrowAlreadyReleased bool
	PayoutLocalFundingCovered bool
	PayoutPayinEvidenceStatus string
	PayoutDispatchClaimStatus string
	PayoutOutcomeReview entity.RefundPayoutOutcomeReview
}

type RefundRequestViewRepository interface {
	FindRefundRequestSnapshot(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*RefundRequestSnapshot, error)
}

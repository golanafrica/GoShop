package paymentdto

import (
	"time"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

// RefundRequestResponse separates the request from any completed refund.
// The funding quote is an estimate based on recorded local values.
type RefundRequestResponse struct {
	ID uuid.UUID `json:"id"`
	PaymentID uuid.UUID `json:"payment_id"`
	Status entity.PaymentRefundStatus `json:"status"`
	AmountCents int64 `json:"amount_cents"`
	FundingStatus string `json:"funding_status"`
	ProtectedEscrowCents int64 `json:"protected_escrow_cents"`
	PrincipalReservedCents int64 `json:"principal_reserved_cents,omitempty"`
	PrincipalEscrowReservedCents int64 `json:"principal_escrow_reserved_cents,omitempty"`
	PrincipalMerchantReservedCents int64 `json:"principal_merchant_reserved_cents,omitempty"`
	EscrowAlreadyReleased bool `json:"escrow_already_released"`
	MerchantFaultConfirmed bool `json:"merchant_fault_confirmed"`
	OutgoingFeeReservedCents int64 `json:"outgoing_fee_reserved_cents,omitempty"`
	FundingQuote *entity.RefundFundingQuote `json:"funding_quote,omitempty"`
	FundingBlocker string `json:"funding_blocker,omitempty"`
	PayoutReadiness *entity.RefundPayoutReadiness `json:"payout_readiness,omitempty"`
	DispatchAllowed bool `json:"dispatch_allowed"`
	PayoutOutcomeReview *entity.RefundPayoutOutcomeReview `json:"payout_outcome_review,omitempty"`
	PayoutDispatchClaimStatus string `json:"payout_dispatch_claim_status,omitempty"`
	PayoutLocalReference string `json:"payout_local_reference,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	CancelledAt *time.Time `json:"cancelled_at,omitempty"`
	CancelledBy *uuid.UUID `json:"cancelled_by,omitempty"`
}

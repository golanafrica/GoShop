package entity

import (
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
)

const RefundCommissionRetainedForMerchantFault = "merchant_fault_commission_retained"

// An explicit, internal administrative decision. The outgoing fee ceiling
// is an approved funding limit, not a fee observed from YengaPay.
type RefundMerchantFaultDecision struct {
	RefundID       uuid.UUID
	PaymentID      uuid.UUID
	ShopID         uuid.UUID
	DisputeID      uuid.UUID
	DecidedBy      uuid.UUID
	Reason         string
	FeeBasis       string
	AmountCents    int64
	OutgoingFeeCap int64
	DecidedAt      time.Time
}

// QuoteMerchantFaultRefund leaves GoShop's original commission intact and
// returns the entire adjudicated amount to the customer. First refund only.
// With held escrow, only the merchant's net portion may fund the principal.
// The merchant also covers the explicitly approved outgoing fee ceiling.
func QuoteMerchantFaultRefund(gross, fees, commission, requested, merchantAvailable, feeCap int64, released bool) (*RefundFundingQuote, error) {
	if gross <= 0 || fees < 0 || fees > gross || commission < 0 || commission > gross-fees ||
		requested <= 0 || requested > gross || merchantAvailable < 0 || feeCap < 0 {
		return nil, errors.New("invalid merchant fault refund funding inputs")
	}
	q := &RefundFundingQuote{
		CustomerRefundCents: requested, OriginalProviderFeesCents: fees,
		OriginalCommissionCents: commission, CommissionPolicy: RefundCommissionRetainedForMerchantFault,
		OriginalFeePolicy: "merchant_bears_nonreturned_original_fees",
		MerchantAvailableCents: merchantAvailable, OutgoingFeesUnquoted: true,
		OutgoingFeeCapCents: &feeCap,
	}
	if !released {
		q.EscrowContributionCents = gross - fees - commission
		if q.EscrowContributionCents > requested {
			q.EscrowContributionCents = requested
		}
	}
	q.MerchantWalletContributionCents = requested - q.EscrowContributionCents
	if q.MerchantWalletContributionCents > math.MaxInt64-feeCap {
		return nil, errors.New("merchant refund funding overflow")
	}
	q.MerchantTotalRequiredCents = q.MerchantWalletContributionCents + feeCap
	if q.MerchantTotalRequiredCents > merchantAvailable {
		q.MerchantShortfallCents = q.MerchantTotalRequiredCents - merchantAvailable
	}
	return q, nil
}

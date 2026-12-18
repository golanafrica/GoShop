package entity

import (
	"errors"
	"math/big"
)

// RefundFundingQuote is an accounting estimate, never proof of cash
// availability, a reservation, or permission to dispatch. The old proportional quote
// remains for historical calculations only. New merchant-fault refunds use
// QuoteMerchantFaultRefund after a recorded administrative decision.
type RefundFundingQuote struct {
	CustomerRefundCents int64 `json:"customer_refund_cents"`
	OriginalProviderFeesCents int64 `json:"original_provider_fees_cents"`
	OriginalCommissionCents int64 `json:"original_commission_cents"`
	CommissionReversalCents int64 `json:"commission_reversal_cents"`
	EscrowContributionCents int64 `json:"escrow_contribution_cents"`
	MerchantWalletContributionCents int64 `json:"merchant_wallet_contribution_cents"`
	PlatformContributionCents int64 `json:"platform_contribution_cents"`
	MerchantAvailableCents int64 `json:"merchant_available_cents"`
	MerchantShortfallCents int64 `json:"merchant_shortfall_cents"`
	OriginalFeePolicy string `json:"original_fee_policy"`
	CommissionPolicy string `json:"commission_policy"`
	OutgoingFeesUnquoted bool `json:"outgoing_fees_unquoted"`
	OutgoingFeeCapCents *int64 `json:"outgoing_fee_cap_cents,omitempty"`
	MerchantTotalRequiredCents int64 `json:"merchant_total_required_cents,omitempty"`
	DispatchAllowed bool `json:"dispatch_allowed"`
}

// RefundCommissionDelta uses cumulative floor rounding. Partitioning a full
// refund into many parts cannot reverse more (or less) than the original
// commission. big.Int avoids multiplication overflow for int64 minor units.
func RefundCommissionDelta(gross, commission, previous, requested int64) (int64, error) {
	if gross <= 0 || commission < 0 || commission > gross || previous < 0 || previous > gross ||
		requested <= 0 || requested > gross-previous {
		return 0, errors.New("invalid refund commission inputs")
	}
	proRata := func(cumulative int64) int64 {
		n := new(big.Int).Mul(big.NewInt(commission), big.NewInt(cumulative))
		return n.Quo(n, big.NewInt(gross)).Int64()
	}
	return proRata(previous+requested) - proRata(previous), nil
}

// QuoteFirstOrderRefund is the prior proportional calculation; it must not
// be used to fund a new refund. It models the first refund only, using immutable original
// gross, fee and commission values plus a matched escrow. Previously refunded
// payments need a reconciled history before deriving the current funding split.
func QuoteFirstOrderRefund(gross, fees, commission, requested, merchantAvailable int64, released bool) (*RefundFundingQuote, error) {
	if gross <= 0 || fees < 0 || fees > gross || commission < 0 || commission > gross-fees ||
		requested <= 0 || requested > gross || merchantAvailable < 0 {
		return nil, errors.New("invalid refund funding inputs")
	}
	reversal, err := RefundCommissionDelta(gross, commission, 0, requested)
	if err != nil {
		return nil, err
	}
	q := &RefundFundingQuote{
		CustomerRefundCents: requested,
		OriginalProviderFeesCents: fees,
		OriginalCommissionCents: commission,
		CommissionReversalCents: reversal,
		MerchantAvailableCents: merchantAvailable,
		OriginalFeePolicy: "merchant_bears_nonreturned_original_fees",
		CommissionPolicy: "proportional_cumulative_floor",
		OutgoingFeesUnquoted: true,
		DispatchAllowed: false,
	}
	if released {
		// Original fees are already reflected in the merchant's original
		// net sale credit. Never charge them a second time.
		q.PlatformContributionCents = reversal
		q.MerchantWalletContributionCents = requested - reversal
	} else {
		// Held escrow includes the original commission. Preserve the
		// commission attributable to the non-refunded part.
		escrowAvailable := gross - fees - (commission - reversal)
		q.EscrowContributionCents = requested
		if q.EscrowContributionCents > escrowAvailable {
			q.EscrowContributionCents = escrowAvailable
		}
		q.MerchantWalletContributionCents = requested - q.EscrowContributionCents
	}
	if q.MerchantWalletContributionCents > merchantAvailable {
		q.MerchantShortfallCents = q.MerchantWalletContributionCents - merchantAvailable
	}
	return q, nil
}

// RefundMerchantAvailable is a read-only estimate. Existing held funds and
// debt cannot be used, and a frozen or malformed wallet is not funding.
func RefundMerchantAvailable(balance, held, debt int64, frozen bool) int64 {
	if frozen || held < 0 || debt < 0 || balance <= held {
		return 0
	}
	free := balance - held
	if free <= debt {
		return 0
	}
	return free - debt
}

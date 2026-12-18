package entity

import (
	"math"
	"time"

	"github.com/google/uuid"
)

const (
	RefundPayinStatusLocalReview = "local_review_required"
	RefundPayinStatusMissing     = "missing_or_invalid"
	RefundPayinStatusStale       = "stale"
	RefundPayinStatusFresh       = "fresh"
)

// A point-in-time snapshot of the prepared refund. Internal only: identity
// includes the original recipient. Do not expose this structure via HTTP.
type RefundPayoutPreflightSnapshot struct {
	Identity RefundPayoutIdentity
	FeeCapCents int64
	MaxDebitCents int64
	ReservedAt time.Time
	PayinTransactionID string
	PayinPaymentIntentID string
	PayinProjectID string
	PayinObservedAt time.Time
	PayinRecordedAt time.Time
}

func (s RefundPayoutPreflightSnapshot) Valid(now time.Time) bool {
	i := s.Identity
	method, ok := RefundPayinPayoutMethod(i.PayinSource)
	_, destErr := RefundPayoutCandidate(i.DestNumber, i.DestNumber, i.PayinSource)
	return i.RefundID != uuid.Nil && i.PaymentID != uuid.Nil && i.ShopID != uuid.Nil && i.PreparedBy != uuid.Nil &&
		i.LocalReference == RefundPayoutLocalReference(i.RefundID) &&
		i.Currency == CurrencyXOF && i.Scope.Validate() == nil && i.ProviderPayoutID == nil &&
		ok && method == i.Scope.PaymentMethod && destErr == nil &&
		i.AmountCents > 0 && i.AmountCents%100 == 0 && s.FeeCapCents >= 0 && s.FeeCapCents%100 == 0 &&
		i.AmountCents <= math.MaxInt64-s.FeeCapCents && s.MaxDebitCents == i.AmountCents+s.FeeCapCents &&
		!i.PreparedAt.IsZero() && !s.ReservedAt.IsZero() &&
		ValidOriginalRefundPayinRef(s.PayinTransactionID) && ValidOriginalRefundPayinRef(s.PayinPaymentIntentID) &&
		s.PayinTransactionID != s.PayinPaymentIntentID &&
		refundPayinObservedRef.MatchString(s.PayinTransactionID) &&
		refundPayinObservedRef.MatchString(s.PayinPaymentIntentID) &&
		(s.PayinTransactionID == i.OriginalPayinRef || s.PayinPaymentIntentID == i.OriginalPayinRef) &&
		refundPayoutScopeID.MatchString(s.PayinProjectID) && s.PayinProjectID != i.Scope.ProjectID &&
		!s.PayinObservedAt.IsZero() && !s.PayinRecordedAt.IsZero() &&
		!s.PayinObservedAt.Before(now.Add(-2*time.Minute)) && !s.PayinObservedAt.After(now) &&
		!s.PayinRecordedAt.Before(now.Add(-2*time.Minute)) && !s.PayinRecordedAt.After(now)
}

// These fields describe required provider guarantees, NOT a documented
// YengaPay response or a public input schema. A future trusted adapter must
// establish both a provider-enforced debit/fee bound and an exclusive
// reservation of provider-side funds for this exact payout (not a balance
// snapshot). There is deliberately no live adapter or dispatch logic.
type RefundPayoutProviderGuarantee struct {
	Scope RefundPayoutScope
	LocalReference string
	Destination string
	Currency Currency
	PrincipalCents int64
	GuaranteedFeeCeilingCents *int64
	ExclusivelyReservedDebitCents *int64
	FeeGuaranteeID string
	LiquidityGuaranteeID string
	ObservedAt time.Time
	ValidUntil time.Time
}

// Safe public diagnostic only. A successful assessment is NOT an
// authorization. DispatchAllowed remains false even for valid test evidence.
type RefundPayoutReadiness struct {
	LocalFundingCovered bool `json:"local_funding_covered"`
	PayinEvidenceStatus string `json:"payin_evidence_status"`
	ApprovedFeeCapCents *int64 `json:"approved_outgoing_fee_cap_cents,omitempty"`
	MaxLocalDebitCents *int64 `json:"max_local_debit_cents,omitempty"`
	ProviderGuaranteesVerified bool `json:"provider_guarantees_verified"`
	DispatchAllowed bool `json:"dispatch_allowed"`
	Blockers []string `json:"blockers"`
}

func NewRefundPayoutReadiness(local bool, status string, principal, feeCap int64) RefundPayoutReadiness {
	r := RefundPayoutReadiness{PayinEvidenceStatus: RefundPayinStatusLocalReview, Blockers: []string{"local_funding_or_identity_review_required", "provider_fee_guarantee_required", "provider_exclusive_liquidity_guarantee_required", "dispatch_not_enabled"}}
	if !local || principal <= 0 || principal%100 != 0 || feeCap < 0 || feeCap%100 != 0 || principal > math.MaxInt64-feeCap {
		return r
	}
	maxDebit := principal + feeCap
	r.LocalFundingCovered = true
	r.ApprovedFeeCapCents = &feeCap
	r.MaxLocalDebitCents = &maxDebit
	r.PayinEvidenceStatus = status
	r.Blockers = []string{"provider_fee_guarantee_required", "provider_exclusive_liquidity_guarantee_required", "dispatch_not_enabled"}
	switch status {
	case RefundPayinStatusFresh:
	case RefundPayinStatusStale:
		r.Blockers = append(r.Blockers, "fresh_payin_evidence_required")
	default:
		r.PayinEvidenceStatus = RefundPayinStatusMissing
		r.Blockers = append(r.Blockers, "fresh_payin_evidence_required")
	}
	return r
}

// AssessProviderGuarantees is an ephemeral, fail-closed evaluation. It does
// not create or reserve provider funds, or permit a POST. Future dispatch
// must durably consume fresh guarantees with a unique claim.
func (s RefundPayoutPreflightSnapshot) AssessProviderGuarantees(g *RefundPayoutProviderGuarantee, now time.Time) RefundPayoutReadiness {
	if !s.Valid(now) {
		return NewRefundPayoutReadiness(false, RefundPayinStatusLocalReview, 0, 0)
	}
	r := NewRefundPayoutReadiness(true, RefundPayinStatusFresh, s.Identity.AmountCents, s.FeeCapCents)
	if g == nil {
		return r
	}
	i := s.Identity
	if g.Scope != i.Scope || g.LocalReference != i.LocalReference || g.Destination != i.DestNumber ||
		g.Currency != i.Currency || g.PrincipalCents != i.AmountCents ||
		g.ObservedAt.IsZero() || g.ObservedAt.Before(now.Add(-2*time.Minute)) || g.ObservedAt.After(now) ||
		!g.ValidUntil.After(now) || !g.ValidUntil.After(g.ObservedAt) {
		r.Blockers = append(r.Blockers, "provider_guarantee_identity_or_expiry_mismatch")
		return r
	}
	r.Blockers = []string{"dispatch_not_enabled"}
	feeValid := g.GuaranteedFeeCeilingCents != nil && refundPayinObservedRef.MatchString(g.FeeGuaranteeID) &&
		*g.GuaranteedFeeCeilingCents >= 0 && *g.GuaranteedFeeCeilingCents%100 == 0 &&
		*g.GuaranteedFeeCeilingCents <= s.FeeCapCents
	if !feeValid {
		r.Blockers = append(r.Blockers, "provider_fee_guarantee_required_or_exceeds_cap")
	}
	liquidityValid := false
	if feeValid && g.ExclusivelyReservedDebitCents != nil && refundPayinObservedRef.MatchString(g.LiquidityGuaranteeID) {
		// Safe: amount + approved cap already passed overflow validation.
		debit := i.AmountCents + *g.GuaranteedFeeCeilingCents
		liquidityValid = *g.ExclusivelyReservedDebitCents >= debit && *g.ExclusivelyReservedDebitCents%100 == 0
	}
	if !liquidityValid {
		r.Blockers = append(r.Blockers, "provider_exclusive_liquidity_guarantee_required_or_insufficient")
	}
	r.ProviderGuaranteesVerified = feeValid && liquidityValid
	return r
}

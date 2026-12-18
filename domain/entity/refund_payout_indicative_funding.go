package entity

import "time"

// RefundPayoutIndicativeFunding is a read-only tariff and balance observation.
// Neither value is an enforceable fee ceiling, quote or exclusive reservation.
// A local reference correlates the request, not an identity supplied by YengaPay.
type RefundPayoutIndicativeFunding struct {
	Scope RefundPayoutScope
	LocalReference string
	PrincipalCents, ApprovedFeeCapCents int64
	OperatorActive bool
	PublishedFeeBasisPoints int64
	MinimumCents, MaximumCents, ProjectBalanceCents int64
	ObservedAt time.Time
}

// RefundPayoutIndicativeDiagnostic deliberately omits the shared project balance,
// provider IDs and beneficiary. No public handler uses this type.
type RefundPayoutIndicativeDiagnostic struct {
	OperatorActive bool `json:"operator_active"`
	PrincipalWithinLimits bool `json:"principal_within_limits"`
	BalanceCoversApprovedMaximum bool `json:"balance_covers_approved_maximum"`
	PublishedFeeBasisPoints int64 `json:"published_fee_basis_points"`
	ProviderGuaranteesVerified bool `json:"provider_guarantees_verified"`
	DispatchAllowed bool `json:"dispatch_allowed"`
	SettlementAllowed bool `json:"settlement_allowed"`
	Blockers []string `json:"blockers"`
}

// InspectIndicativeFunding uses the protected local snapshot, not a requested
// amount. Do not estimate an actual fee from a percentage: the provider's
// rounding, minimum fees and withdrawal-fee semantics need independent proof.
func (s RefundPayoutPreflightSnapshot) InspectIndicativeFunding(o *RefundPayoutIndicativeFunding, now time.Time) (*RefundPayoutIndicativeDiagnostic, bool) {
	if !s.Valid(now) || s.Identity.Scope.Environment != "sandbox" || o == nil ||
		o.Scope != s.Identity.Scope || o.LocalReference != s.Identity.LocalReference ||
		o.PrincipalCents != s.Identity.AmountCents || o.ApprovedFeeCapCents != s.FeeCapCents ||
		o.PublishedFeeBasisPoints < 0 || o.PublishedFeeBasisPoints > 10000 ||
		o.MinimumCents <= 0 || o.MinimumCents%100 != 0 ||
		o.MaximumCents < o.MinimumCents || o.MaximumCents%100 != 0 ||
		o.ProjectBalanceCents < 0 || o.ObservedAt.IsZero() ||
		o.ObservedAt.Before(now.Add(-2*time.Minute)) || o.ObservedAt.After(now) {
		return nil, false
	}

	result := &RefundPayoutIndicativeDiagnostic{
		OperatorActive: o.OperatorActive,
		PrincipalWithinLimits: o.PrincipalCents >= o.MinimumCents && o.PrincipalCents <= o.MaximumCents,
		BalanceCoversApprovedMaximum: o.ProjectBalanceCents >= s.MaxDebitCents,
		PublishedFeeBasisPoints: o.PublishedFeeBasisPoints,
		Blockers: []string{"provider_fee_guarantee_required", "provider_exclusive_liquidity_guarantee_required", "dispatch_not_enabled", "settlement_not_enabled"},
	}
	if !result.OperatorActive {
		result.Blockers = append(result.Blockers, "provider_operator_inactive")
	}
	if !result.PrincipalWithinLimits {
		result.Blockers = append(result.Blockers, "provider_principal_outside_limits")
	}
	if !result.BalanceCoversApprovedMaximum {
		result.Blockers = append(result.Blockers, "provider_balance_below_approved_maximum")
	}
	return result, true
}

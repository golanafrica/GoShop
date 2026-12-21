package entity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefundPayoutIndicativeFundingNeverAuthorizesMoney(t *testing.T) {
	now := time.Now().UTC()
	s := testRefundPayoutPreflight(now)
	base := RefundPayoutIndicativeFunding{
		Scope: s.Identity.Scope, LocalReference: s.Identity.LocalReference,
		PrincipalCents: 50000, ApprovedFeeCapCents: 200,
		OperatorActive: true, PublishedFeeBasisPoints: 150,
		MinimumCents: 20000, MaximumCents: 200000000, ProjectBalanceCents: 50200,
		ObservedAt: now,
	}
	result, ok := s.InspectIndicativeFunding(&base, now)
	require.True(t, ok)
	require.True(t, result.OperatorActive)
	require.True(t, result.PrincipalWithinLimits)
	require.True(t, result.BalanceCoversApprovedMaximum)
	require.False(t, result.ProviderGuaranteesVerified)
	require.False(t, result.DispatchAllowed)
	require.False(t, result.SettlementAllowed)
	require.Contains(t, result.Blockers, "provider_fee_guarantee_required")
	require.Contains(t, result.Blockers, "provider_exclusive_liquidity_guarantee_required")

	bad := base
	bad.OperatorActive = false
	bad.MinimumCents = 50100
	bad.ProjectBalanceCents = 50199
	result, ok = s.InspectIndicativeFunding(&bad, now)
	require.True(t, ok)
	require.False(t, result.OperatorActive)
	require.False(t, result.PrincipalWithinLimits)
	require.False(t, result.BalanceCoversApprovedMaximum)
	require.Contains(t, result.Blockers, "provider_operator_inactive")
	require.Contains(t, result.Blockers, "provider_principal_outside_limits")
	require.Contains(t, result.Blockers, "provider_balance_below_approved_maximum")
	require.False(t, result.DispatchAllowed)

	for _, tc := range []struct {
		name string
		change func(*RefundPayoutIndicativeFunding)
	}{
		{"foreign project", func(o *RefundPayoutIndicativeFunding) { o.Scope.ProjectID = "other" }},
		{"foreign reference", func(o *RefundPayoutIndicativeFunding) { o.LocalReference = "other" }},
		{"wrong principal", func(o *RefundPayoutIndicativeFunding) { o.PrincipalCents++ }},
		{"wrong cap", func(o *RefundPayoutIndicativeFunding) { o.ApprovedFeeCapCents++ }},
		{"negative percentage", func(o *RefundPayoutIndicativeFunding) { o.PublishedFeeBasisPoints = -1 }},
		{"negative balance", func(o *RefundPayoutIndicativeFunding) { o.ProjectBalanceCents = -1 }},
		{"invalid limit", func(o *RefundPayoutIndicativeFunding) { o.MaximumCents = 1 }},
		{"stale", func(o *RefundPayoutIndicativeFunding) { o.ObservedAt = now.Add(-3*time.Minute) }},
		{"future", func(o *RefundPayoutIndicativeFunding) { o.ObservedAt = now.Add(time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := base
			tc.change(&o)
			got, ok := s.InspectIndicativeFunding(&o, now)
			require.False(t, ok)
			require.Nil(t, got)
		})
	}
	// Even a syntactically valid production identity cannot use this path.
	s.Identity.Scope.Environment = "production"
	base.Scope.Environment = "production"
	result, ok = s.InspectIndicativeFunding(&base, now)
	require.False(t, ok)
	require.Nil(t, result)
}

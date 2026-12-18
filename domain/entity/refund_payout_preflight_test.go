package entity

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func testRefundPayoutPreflight(now time.Time) RefundPayoutPreflightSnapshot {
	id := uuid.New()
	return RefundPayoutPreflightSnapshot{
		Identity: RefundPayoutIdentity{
			RefundID: id, PaymentID: uuid.New(), ShopID: uuid.New(), PreparedBy: uuid.New(),
			LocalReference: RefundPayoutLocalReference(id), Currency: CurrencyXOF,
			AmountCents: 50000, OriginalPayinRef: "intent-1", PayinSource: "OrangeMoneyAPI",
			DestNumber: "+22671234567", PreparedAt: now.Add(-time.Minute),
			Scope: RefundPayoutScope{Environment: "sandbox", OrganizationID: "org", ProjectID: "payout", PaymentMethod: "ORANGE_MONEY"},
		},
		FeeCapCents: 200, MaxDebitCents: 50200, ReservedAt: now.Add(-time.Minute),
		PayinTransactionID: "YP-example", PayinPaymentIntentID: "intent-1", PayinProjectID: "payin",
		PayinObservedAt: now.Add(-time.Second), PayinRecordedAt: now.Add(-time.Second),
	}
}

func TestRefundPayoutPreflight_FailsClosedWithoutExactProviderGuarantees(t *testing.T) {
	now := time.Now().UTC()
	s := testRefundPayoutPreflight(now)
	require.True(t, s.Valid(now))
	fee, reserved := int64(200), int64(50200)
	base := RefundPayoutProviderGuarantee{
		Scope: s.Identity.Scope, LocalReference: s.Identity.LocalReference,
		Destination: s.Identity.DestNumber, Currency: CurrencyXOF, PrincipalCents: 50000,
		GuaranteedFeeCeilingCents: &fee, ExclusivelyReservedDebitCents: &reserved,
		FeeGuaranteeID: "fee-1", LiquidityGuaranteeID: "liquidity-1",
		ObservedAt: now.Add(-time.Second), ValidUntil: now.Add(time.Minute),
	}
	result := s.AssessProviderGuarantees(nil, now)
	require.True(t, result.LocalFundingCovered)
	require.False(t, result.ProviderGuaranteesVerified)
	require.False(t, result.DispatchAllowed)
	require.Contains(t, result.Blockers, "provider_fee_guarantee_required")
	require.Contains(t, result.Blockers, "provider_exclusive_liquidity_guarantee_required")
	// Even simulated complete guarantees do not authorize dispatch.
	result = s.AssessProviderGuarantees(&base, now)
	require.True(t, result.ProviderGuaranteesVerified)
	require.False(t, result.DispatchAllowed)
	require.Equal(t, []string{"dispatch_not_enabled"}, result.Blockers)

	for _, tc := range []struct{
		name string
		mutate func(*RefundPayoutProviderGuarantee)
	}{
		{"wrong organization", func(g *RefundPayoutProviderGuarantee){g.Scope.OrganizationID = "other"}},
		{"wrong environment", func(g *RefundPayoutProviderGuarantee){g.Scope.Environment = "production"}},
		{"wrong project", func(g *RefundPayoutProviderGuarantee){g.Scope.ProjectID = "other"}},
		{"wrong method", func(g *RefundPayoutProviderGuarantee){g.Scope.PaymentMethod = "MOOV_MONEY"}},
		{"wrong destination", func(g *RefundPayoutProviderGuarantee){g.Destination = "+22671234568"}},
		{"wrong reference", func(g *RefundPayoutProviderGuarantee){g.LocalReference = "other"}},
		{"wrong principal", func(g *RefundPayoutProviderGuarantee){g.PrincipalCents--}},
		{"missing fee", func(g *RefundPayoutProviderGuarantee){g.GuaranteedFeeCeilingCents = nil}},
		{"non-guaranteed fee", func(g *RefundPayoutProviderGuarantee){g.FeeGuaranteeID = ""}},
		{"fee exceeds local cap", func(g *RefundPayoutProviderGuarantee){n := int64(300); g.GuaranteedFeeCeilingCents = &n}},
		{"negative fee", func(g *RefundPayoutProviderGuarantee){n := int64(-100); g.GuaranteedFeeCeilingCents = &n}},
		{"missing exclusive reserve", func(g *RefundPayoutProviderGuarantee){g.ExclusivelyReservedDebitCents = nil}},
		{"balance only, no reservation proof", func(g *RefundPayoutProviderGuarantee){g.LiquidityGuaranteeID = ""}},
		{"insufficient external reservation", func(g *RefundPayoutProviderGuarantee){n := int64(50100);g.ExclusivelyReservedDebitCents = &n}},
		{"expired", func(g *RefundPayoutProviderGuarantee){g.ValidUntil = now}},
		{"stale", func(g *RefundPayoutProviderGuarantee){g.ObservedAt = now.Add(-time.Hour)}},
		{"future", func(g *RefundPayoutProviderGuarantee){g.ObservedAt = now.Add(time.Hour);g.ValidUntil = now.Add(2*time.Hour)}},
	} {
		t.Run(tc.name,func(t *testing.T){
			g := base
			tc.mutate(&g)
			got := s.AssessProviderGuarantees(&g, now)
			require.False(t, got.ProviderGuaranteesVerified)
			require.False(t, got.DispatchAllowed)
			require.Greater(t,len(got.Blockers),1)
		})
	}
	// Explicit zero fee is different from missing fee evidence.
	zero := int64(0)
	s.FeeCapCents, s.MaxDebitCents = 0, 50000
	base.GuaranteedFeeCeilingCents = &zero
	require.True(t, s.AssessProviderGuarantees(&base, now).ProviderGuaranteesVerified)
	base.GuaranteedFeeCeilingCents = nil
	require.False(t, s.AssessProviderGuarantees(&base, now).ProviderGuaranteesVerified)
	// A fresh provider guarantee cannot replace a stale prior pay-in.
	require.False(t, s.AssessProviderGuarantees(&base, now.Add(3*time.Minute)).LocalFundingCovered)
	require.False(t, NewRefundPayoutReadiness(true, RefundPayinStatusFresh, math.MaxInt64-7, 100).LocalFundingCovered)
}

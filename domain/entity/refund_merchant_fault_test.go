package entity

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuoteMerchantFaultRefund(t *testing.T) {
	for _, tc := range []struct {
		name string
		requested, available, feeCap int64
		released bool
		escrow, wallet, total, shortfall int64
	}{
		{"full held", 50000, 1000, 500, false, 48000, 2000, 2500, 1500},
		{"full released", 50000, 51000, 500, true, 0, 50000, 50500, 0},
		{"partial held", 10000, 100, 500, false, 10000, 0, 500, 400},
		{"partial released", 10000, 10000, 500, true, 0, 10000, 10500, 500},
		{"explicit zero cap", 50000, 2000, 0, false, 48000, 2000, 2000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := QuoteMerchantFaultRefund(50000, 1000, 1000, tc.requested, tc.available, tc.feeCap, tc.released)
			require.NoError(t, err)
			require.Equal(t, tc.requested, q.CustomerRefundCents)
			require.Equal(t, tc.escrow, q.EscrowContributionCents)
			require.Equal(t, tc.wallet, q.MerchantWalletContributionCents)
			require.Equal(t, tc.total, q.MerchantTotalRequiredCents)
			require.Equal(t, tc.shortfall, q.MerchantShortfallCents)
			require.Equal(t, tc.feeCap, *q.OutgoingFeeCapCents)
			require.Zero(t, q.PlatformContributionCents)
			require.Zero(t, q.CommissionReversalCents)
			require.True(t, q.OutgoingFeesUnquoted)
			require.False(t, q.DispatchAllowed)
		})
	}
	_, err := QuoteMerchantFaultRefund(1000, 0, 0, 1000, 0, -1, false)
	require.Error(t, err)
	_, err = QuoteMerchantFaultRefund(math.MaxInt64, 0, 0, math.MaxInt64, 0, 1, true)
	require.Error(t, err)
}

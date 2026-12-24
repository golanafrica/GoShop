package entity

import (
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWalletRefundReserveAvailable(t *testing.T) {
	shopID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	for _, tc := range []struct {
		name string
		w    MerchantWallet
		want int64
	}{
		{"separate pools and debt", MerchantWallet{ShopID: shopID, BalanceCents: 1000, HeldCents: 300, RefundReservedCents: 400, DebtCents: 100}, 200},
		{"all funds reserved", MerchantWallet{ShopID: shopID, BalanceCents: 1000, HeldCents: 300, RefundReservedCents: 700}, 0},
		{"negative balance", MerchantWallet{ShopID: shopID, BalanceCents: math.MinInt64, HeldCents: 10, RefundReservedCents: 1}, 0},
		{"overflowing pools", MerchantWallet{ShopID: shopID, BalanceCents: math.MaxInt64, HeldCents: math.MaxInt64, RefundReservedCents: 1, DebtCents: math.MaxInt64}, 0},
		{"invalid reserve", MerchantWallet{ShopID: shopID, BalanceCents: 1000, RefundReservedCents: -1}, 0},
		{"invalid debt", MerchantWallet{ShopID: shopID, BalanceCents: 1000, DebtCents: -1}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.w.AvailableCents())
		})
	}
}

func TestWalletRefundReserveCannotBeSpentOrReleasedAsOrdinaryHold(t *testing.T) {
	shopID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	w := MerchantWallet{ShopID: shopID, BalanceCents: 1000, HeldCents: 300, RefundReservedCents: 400, MaxNegativeBalanceCents: -1000}
	before := w
	require.Error(t, w.RequestPayout(301))
	require.Error(t, w.Debit(301))
	require.Error(t, w.ApplyClawback(301))
	require.Error(t, w.Hold(301))
	require.Error(t, w.ReleaseHeld(301))
	require.False(t, w.CanCoverCommission(301))
	ok, err := w.DebitCommission(301)
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, before, w)

	require.NoError(t, w.Debit(300))
	require.Equal(t, int64(700), w.BalanceCents)
	require.Zero(t, w.AvailableCents())
	require.NoError(t, w.ReleaseHeld(300))
	require.Equal(t, int64(400), w.RefundReservedCents)
	require.Equal(t, int64(300), w.AvailableCents())
	ok, err = w.DebitCommission(300)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(400), w.BalanceCents)
	require.Error(t, w.Debit(1))
	require.NoError(t, w.Validate())
}

func TestWalletRefundReserveClawbackUsesDebtForShortfall(t *testing.T) {
	shopID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	w := MerchantWallet{ShopID: shopID, BalanceCents: 1000, HeldCents: 300, RefundReservedCents: 400, DebtCents: 100}
	fromBalance, toDebt, err := w.ApplyClawbackToDebt(500)
	require.NoError(t, err)
	require.Equal(t, int64(200), fromBalance)
	require.Equal(t, int64(300), toDebt)
	require.Equal(t, int64(800), w.BalanceCents)
	require.Equal(t, int64(400), w.DebtCents)
	require.Equal(t, int64(400), w.RefundReservedCents)
	require.Equal(t, int64(300), w.HeldCents)
	require.Zero(t, w.AvailableCents())
}

package entity

import (
	"math"
	"testing"
)

func TestQuoteFirstOrderRefundMerchantBearsFees(t *testing.T) {
	tests := []struct {
		name string
		refund, available int64
		released bool
		escrow, merchant, platform, reversal, shortfall int64
	}{
		{"full held", 50000, 1000, false, 49000, 1000, 0, 1000, 0},
		{"full released insufficient", 50000, 20000, true, 0, 49000, 1000, 1000, 29000},
		{"partial held", 25000, 0, false, 25000, 0, 0, 500, 0},
		{"partial near full held preserves remaining commission", 49500, 0, false, 48990, 510, 0, 990, 510},
		{"partial released", 25000, 30000, true, 0, 24500, 500, 500, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, err := QuoteFirstOrderRefund(50000, 1000, 1000, tc.refund, tc.available, tc.released)
			if err != nil {
				t.Fatal(err)
			}
			if q.EscrowContributionCents != tc.escrow || q.MerchantWalletContributionCents != tc.merchant ||
				q.PlatformContributionCents != tc.platform || q.CommissionReversalCents != tc.reversal ||
				q.MerchantShortfallCents != tc.shortfall {
				t.Fatalf("wrong funding split %+v", q)
			}
			if q.EscrowContributionCents+q.MerchantWalletContributionCents+q.PlatformContributionCents != tc.refund {
				t.Fatal("funding sources do not equal gross refund")
			}
			if q.DispatchAllowed || !q.OutgoingFeesUnquoted {
				t.Fatal("a quote must never enable dispatch")
			}
		})
	}
}

func TestRefundCommissionCumulativeRounding(t *testing.T) {
	var total, previous int64
	for _, requested := range []int64{1, 2, 17, 80} {
		delta, err := RefundCommissionDelta(100, 7, previous, requested)
		if err != nil {
			t.Fatal(err)
		}
		total += delta
		previous += requested
	}
	if total != 7 {
		t.Fatalf("commission reversal: got %d, want 7", total)
	}
	// The intermediate multiplication would overflow int64.
	delta, err := RefundCommissionDelta(math.MaxInt64, math.MaxInt64-1, 0, math.MaxInt64)
	if err != nil || delta != math.MaxInt64-1 {
		t.Fatalf("overflow-safe calculation failed: %d %v", delta, err)
	}
	if _, err := RefundCommissionDelta(100, 5, 99, 2); err == nil {
		t.Fatal("overrefund amount must be rejected")
	}
}

func TestRefundMerchantAvailablePreservesHeldDebtAndFreeze(t *testing.T) {
	if got := RefundMerchantAvailable(100, 60, 30, false); got != 10 {
		t.Fatalf("available=%d", got)
	}
	for _, got := range []int64{
		RefundMerchantAvailable(100, 60, 30, true),
		RefundMerchantAvailable(math.MinInt64, math.MaxInt64, 1, false),
		RefundMerchantAvailable(100, -1, 0, false),
	} {
		if got != 0 {
			t.Fatalf("unsafe availability: %d", got)
		}
	}
}

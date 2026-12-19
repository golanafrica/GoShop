package entity

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func newSuccessfulPaymentForTest(t *testing.T, amountCents int64) *Payment {
	t.Helper()

	p, err := NewPayment(uuid.New(), uuid.New(), ProviderWave, amountCents)
	if err != nil {
		t.Fatalf("NewPayment() unexpected error: %v", err)
	}
	if err := p.MarkSuccess("provider-ref-test"); err != nil {
		t.Fatalf("MarkSuccess() unexpected error: %v", err)
	}
	return p
}

func TestPayment_MarkPartiallyRefunded_InvalidAmounts(t *testing.T) {
	cases := []struct {
		name   string
		amount int64
	}{
		{name: "zero", amount: 0},
		{name: "negative", amount: -100},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newSuccessfulPaymentForTest(t, 1000)
			err := p.MarkPartiallyRefunded(tc.amount)
			if !errors.Is(err, ErrInvalidAmount) {
				t.Fatalf("MarkPartiallyRefunded(%d) error = %v, want errors.Is(err, ErrInvalidAmount)", tc.amount, err)
			}
		})
	}
}

func TestPayment_MarkPartiallyRefunded_ExceedsAmount(t *testing.T) {
	p := newSuccessfulPaymentForTest(t, 1000)
	err := p.MarkPartiallyRefunded(p.AmountCents + 1)
	if !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("MarkPartiallyRefunded(%d) error = %v, want errors.Is(err, ErrInvalidAmount)", p.AmountCents+1, err)
	}
}

func TestPayment_MarkRefunded_PreservesCompletedAt(t *testing.T) {
	p := newSuccessfulPaymentForTest(t, 1000)
	original := time.Date(2026, time.January, 15, 10, 30, 0, 0, time.UTC)
	p.CompletedAt = &original

	if err := p.MarkRefunded(); err != nil {
		t.Fatalf("MarkRefunded() unexpected error: %v", err)
	}
	if p.CompletedAt == nil || !p.CompletedAt.Equal(original) {
		t.Fatalf("CompletedAt = %v, want unchanged %v", p.CompletedAt, original)
	}
}

package entity

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestPaymentRefundStatusIsValid(t *testing.T) {
	tests := []struct {
		name   string
		status PaymentRefundStatus
		want   bool
	}{
		{"requested", PaymentRefundRequested, true},
		{"cancelled", PaymentRefundCancelled, true},
		{"pending", PaymentRefundPending, true},
		{"completed", PaymentRefundCompleted, true},
		{"failed", PaymentRefundFailed, true},
		{"reconciliation_required", PaymentRefundReconciliationRequired, true},
		{"empty", PaymentRefundStatus(""), false},
		{"unknown", PaymentRefundStatus("unknown"), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.status.IsValid(); got != tc.want {
				t.Fatalf("PaymentRefundStatus(%q).IsValid() = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

func TestPaymentRefundIsOpen(t *testing.T) {
	var nilRefund *PaymentRefund
	if nilRefund.IsOpen() {
		t.Fatal("nil PaymentRefund.IsOpen() = true, want false")
	}

	tests := []struct {
		name   string
		status PaymentRefundStatus
		want   bool
	}{
		{"requested", PaymentRefundRequested, true},
		{"pending", PaymentRefundPending, true},
		{"reconciliation_required", PaymentRefundReconciliationRequired, true},
		{"completed", PaymentRefundCompleted, false},
		{"failed", PaymentRefundFailed, false},
		{"cancelled", PaymentRefundCancelled, false},
		{"unknown", PaymentRefundStatus("unknown"), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &PaymentRefund{Status: tc.status}
			if got := r.IsOpen(); got != tc.want {
				t.Fatalf("PaymentRefund{Status: %q}.IsOpen() = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

func TestPaymentRefundCanTransitionTo(t *testing.T) {
	var nilRefund *PaymentRefund
	if nilRefund.CanTransitionTo(PaymentRefundPending) {
		t.Fatal("nil PaymentRefund.CanTransitionTo(pending) = true, want false")
	}

	allowed := map[PaymentRefundStatus]map[PaymentRefundStatus]bool{
		PaymentRefundRequested: {
			PaymentRefundPending:                true,
			PaymentRefundCancelled:              true,
			PaymentRefundReconciliationRequired: true,
		},
		PaymentRefundPending: {
			PaymentRefundCompleted:              true,
			PaymentRefundFailed:                 true,
			PaymentRefundReconciliationRequired: true,
		},
		PaymentRefundReconciliationRequired: {
			PaymentRefundCompleted: true,
			PaymentRefundFailed:    true,
		},
		PaymentRefundCompleted: {},
		PaymentRefundFailed:    {},
		PaymentRefundCancelled: {},
	}

	allStatuses := []PaymentRefundStatus{
		PaymentRefundRequested,
		PaymentRefundCancelled,
		PaymentRefundPending,
		PaymentRefundCompleted,
		PaymentRefundFailed,
		PaymentRefundReconciliationRequired,
		PaymentRefundStatus("invalid"),
	}

	for _, from := range allStatuses {
		for _, to := range allStatuses {
			want := false
			if targets, ok := allowed[from]; ok {
				want = targets[to]
			}
			r := &PaymentRefund{Status: from}
			if got := r.CanTransitionTo(to); got != want {
				t.Errorf("transition %q -> %q: got %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestPaymentRefundValidate(t *testing.T) {
	validRefund := func() *PaymentRefund {
		return &PaymentRefund{
			ID:             uuid.New(),
			ShopID:         uuid.New(),
			PaymentID:      uuid.New(),
			AmountCents:    5000,
			IdempotencyKey: "refund-key-123",
			Status:         PaymentRefundRequested,
		}
	}

	tests := []struct {
		name    string
		build   func() *PaymentRefund
		wantErr error
	}{
		{"valid", validRefund, nil},
		{"nil refund", func() *PaymentRefund { return nil }, ErrInvalidID},
		{"missing shop ID", func() *PaymentRefund {
			r := validRefund()
			r.ShopID = uuid.Nil
			return r
		}, ErrInvalidShopID},
		{"missing payment ID", func() *PaymentRefund {
			r := validRefund()
			r.PaymentID = uuid.Nil
			return r
		}, ErrInvalidID},
		{"zero amount", func() *PaymentRefund {
			r := validRefund()
			r.AmountCents = 0
			return r
		}, ErrInvalidAmount},
		{"negative amount", func() *PaymentRefund {
			r := validRefund()
			r.AmountCents = -100
			return r
		}, ErrInvalidAmount},
		{"empty idempotency key", func() *PaymentRefund {
			r := validRefund()
			r.IdempotencyKey = ""
			return r
		}, ErrInvalidID},
		{"whitespace idempotency key", func() *PaymentRefund {
			r := validRefund()
			r.IdempotencyKey = "   \t  "
			return r
		}, ErrInvalidID},
		{"invalid status", func() *PaymentRefund {
			r := validRefund()
			r.Status = PaymentRefundStatus("invalid")
			return r
		}, ErrInvalidStatus},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.build().Validate()
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("Validate() unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Validate() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

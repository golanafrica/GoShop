package entity

import (
	"errors"
	"testing"
)

func TestEscrowAccount_ReleaseFunds_DisputedReturnsErrInvalidStatus(t *testing.T) {
	account, err := NewEscrowAccountForOrder("order-123", 10000, 500)
	if err != nil {
		t.Fatalf("NewEscrowAccountForOrder() unexpected error: %v", err)
	}
	if err := account.Dispute(); err != nil {
		t.Fatalf("Dispute() unexpected error: %v", err)
	}
	if account.Status != EscrowAccountDisputed {
		t.Fatalf("Status = %s, want %s", account.Status, EscrowAccountDisputed)
	}

	err = account.ReleaseFunds()
	if !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("ReleaseFunds() error = %v, want errors.Is(err, ErrInvalidStatus)", err)
	}
}

package entity

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestEscrowAccount_ReleaseFunds_DisputedReturnsErrInvalidStatus(t *testing.T) {
	shopID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	orderID := uuid.MustParse("22222222-2222-2222-2222-222222222222")

	account, err := NewEscrowAccountForOrder(shopID, orderID, 10000, 500)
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

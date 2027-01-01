package installmentusecase

import (
	"testing"

	"Goshop/domain/entity"
)

func TestV626_ValidateInstallmentAmountsPolicy(t *testing.T) {
	uc := NewCreateInstallmentOrderUsecase(nil, nil, nil, nil, nil, nil).
		WithMinTrancheAmountCents(entity.DefaultMinProviderAmountCents)

	t.Run("rejects 200 FCFA split in 3 tranches below minimum", func(t *testing.T) {
		amounts := entity.CalculateInstallmentAmount(20000, 3)
		if err := uc.validateInstallmentAmounts(amounts); err == nil {
			t.Fatalf("expected error for amounts %v, got nil", amounts)
		}
	})

	t.Run("accepts 300 FCFA split in 3 tranches at exact minimum", func(t *testing.T) {
		amounts := entity.CalculateInstallmentAmount(30000, 3)
		if err := uc.validateInstallmentAmounts(amounts); err != nil {
			t.Fatalf("unexpected error for amounts %v: %v", amounts, err)
		}
	})

	t.Run("accepts 1000 FCFA split in 3 tranches", func(t *testing.T) {
		amounts := entity.CalculateInstallmentAmount(100000, 3)
		if err := uc.validateInstallmentAmounts(amounts); err != nil {
			t.Fatalf("unexpected error for amounts %v: %v", amounts, err)
		}
	})

	t.Run("rejects non-integer FCFA amount", func(t *testing.T) {
		if err := uc.validateInstallmentAmounts([]int64{10050}); err == nil {
			t.Fatal("expected error for non-integer FCFA amount 10050, got nil")
		}
	})

	t.Run("rejects empty amounts slice", func(t *testing.T) {
		if err := uc.validateInstallmentAmounts([]int64{}); err == nil {
			t.Fatal("expected error for empty amounts slice, got nil")
		}
	})
}

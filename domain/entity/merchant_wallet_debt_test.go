package entity

import (
	"math"
	"testing"
)

func TestCreditWithDebtSweep(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 0, DebtCents: 40000, HeldCents: 0}
	net, swept, err := w.CreditWithDebtSweep(95000)
	if err != nil {
		t.Fatal(err)
	}
	if swept != 40000 || net != 55000 {
		t.Fatalf("swept=%d net=%d", swept, net)
	}
	if w.BalanceCents != 55000 || w.DebtCents != 0 {
		t.Fatalf("balance=%d debt=%d", w.BalanceCents, w.DebtCents)
	}
}

func TestApplyClawbackToDebt(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 30000, DebtCents: 0}
	from, debt, err := w.ApplyClawbackToDebt(95000)
	if err != nil {
		t.Fatal(err)
	}
	if from != 30000 || debt != 65000 {
		t.Fatalf("from=%d toDebt=%d", from, debt)
	}
	if w.BalanceCents != 0 || w.DebtCents != 65000 {
		t.Fatalf("balance=%d debt=%d", w.BalanceCents, w.DebtCents)
	}
}

func TestAvailableCentsWithDebt(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 100000, HeldCents: 10000, DebtCents: 40000}
	if w.AvailableCents() != 50000 {
		t.Fatalf("available=%d", w.AvailableCents())
	}
}

func TestClawbackPreservesHeldFundsAndExistingDebt(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 100000, HeldCents: 60000, DebtCents: 10000}
	from, debt, err := w.ApplyClawbackToDebt(75000)
	if err != nil {
		t.Fatal(err)
	}
	if from != 30000 || debt != 45000 || w.BalanceCents != 70000 || w.HeldCents != 60000 || w.DebtCents != 55000 {
		t.Fatalf("unexpected clawback split: from=%d debt=%d wallet=%+v", from, debt, w)
	}
	if w.AvailableCents() != 0 {
		t.Fatal("clawback must not leave withdrawable funds")
	}
}

func TestClawbackDebtOverflowLeavesWalletUnchanged(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 100, HeldCents: 100, DebtCents: math.MaxInt64}
	before := *w
	if _, _, err := w.ApplyClawbackToDebt(1); err == nil {
		t.Fatal("expected overflow rejection")
	}
	if *w != before {
		t.Fatal("failed clawback mutated wallet")
	}
}

func TestClawbackLegacyCannotConsumeHeldFunds(t *testing.T) {
	w := &MerchantWallet{BalanceCents: 100000, HeldCents: 90000, MaxNegativeBalanceCents: -100000}
	if err := w.ApplyClawback(20000); err == nil {
		t.Fatal("expected rejection")
	}
	if w.BalanceCents != 100000 || w.HeldCents != 90000 {
		t.Fatal("held funds were consumed")
	}
}

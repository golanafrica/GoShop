package paymentusecase

import (
	"context"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type refundPayoutUoWKey struct{}

type fakeRefundPayoutUoW struct {
	calls int
}

func (u *fakeRefundPayoutUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	txCtx := context.WithValue(ctx, refundPayoutUoWKey{}, true)
	return fn(txCtx)
}

type stubRefundPayoutRepoUoW struct {
	repository.PaymentRepository
	repository.RefundPayoutDispatchClaimRepository
	repository.RefundMerchantFaultRepository
	repository.RefundSettlementRehearsalRepository

	claim        *entity.RefundPayoutDispatchClaim
	fault        *entity.RefundMerchantFaultDecision
	rehearsal    *entity.RefundSettlementRehearsal
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubRefundPayoutRepoUoW) WithTX(tx repository.Tx) repository.PaymentRepository {
	s.withTXCalled = true
	return s
}

func (s *stubRefundPayoutRepoUoW) MarkRefundPayoutSubmissionUncertain(ctx context.Context, paymentID, refundID, claimID, ownerID uuid.UUID) (*entity.RefundPayoutDispatchClaim, error) {
	if ctx.Value(refundPayoutUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.claim, nil
}

func (s *stubRefundPayoutRepoUoW) RecordRefundMerchantFaultDecision(ctx context.Context, d *entity.RefundMerchantFaultDecision) (*entity.RefundMerchantFaultDecision, error) {
	if ctx.Value(refundPayoutUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.fault, nil
}

func (s *stubRefundPayoutRepoUoW) RecordRefundSettlementRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundSettlementRehearsal, error) {
	if ctx.Value(refundPayoutUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.rehearsal, nil
}

func TestMarkRefundPayoutSubmissionUncertainByOwner_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	claimID := uuid.New()
	expected := &entity.RefundPayoutDispatchClaim{
		ID:              claimID,
		Status:          entity.RefundPayoutClaimUncertain,
		DispatchAllowed: false,
	}

	uow := &fakeRefundPayoutUoW{}
	repo := &stubRefundPayoutRepoUoW{claim: expected}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.MarkRefundPayoutSubmissionUncertainByOwner(ctx, uuid.New(), uuid.New(), claimID, uuid.New())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != expected || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx path without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

func TestRecordRefundMerchantFaultDecision_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	decision := entity.RefundMerchantFaultDecision{
		DecidedBy:      uuid.New(),
		RefundID:       uuid.New(),
		PaymentID:      uuid.New(),
		DisputeID:      uuid.New(),
		AmountCents:    5000,
		OutgoingFeeCap: 500,
		Reason:         "merchant failed to ship",
		FeeBasis:       "standard_mobile_money_fee",
	}
	expected := &decision

	uow := &fakeRefundPayoutUoW{}
	repo := &stubRefundPayoutRepoUoW{fault: expected}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.RecordRefundMerchantFaultDecision(ctx, decision)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != expected || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx path without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

func TestRecordRefundSettlementRehearsal_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	refundID := uuid.New()
	batchID := uuid.New()
	expected := &entity.RefundSettlementRehearsal{
		BatchID:                 batchID,
		RefundID:                refundID,
		PaymentID:               paymentID,
		ShopID:                  shopID,
		SandboxOnly:             true,
		SettlementAllowed:       false,
		RetryAllowed:            false,
		CommissionDeltaCents:    0,
		WalletBalanceDeltaCents: -5000,
		WalletLedgerDeltaCents:  -5000,
	}

	uow := &fakeRefundPayoutUoW{}
	repo := &stubRefundPayoutRepoUoW{rehearsal: expected}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.RecordRefundSettlementRehearsal(ctx, paymentID, refundID, batchID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != expected || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx path without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

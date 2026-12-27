package paymentusecase

import (
	"context"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type refundCoreUoWKey struct{}

type fakeRefundCoreUoW struct {
	calls int
}

func (u *fakeRefundCoreUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	txCtx := context.WithValue(ctx, refundCoreUoWKey{}, true)
	return fn(txCtx)
}

type stubRefundCoreRepoUoW struct {
	repository.PaymentRepository
	repository.RefundRequestOwnerAuthorizer
	repository.RefundRequestCancellationRepository
	repository.RefundPrincipalReservationRepository

	payment         *entity.Payment
	createdRefund   *entity.PaymentRefund
	reservation     *entity.RefundPrincipalReservation
	cancelled       bool
	statusUpdated   bool
	reversed        bool
	ownerLocked     bool
	sawTxCtx        bool
	withTXCalled    bool
}

func (s *stubRefundCoreRepoUoW) WithTX(tx repository.Tx) repository.PaymentRepository {
	s.withTXCalled = true
	return s
}

func (s *stubRefundCoreRepoUoW) LockRefundRequestOwner(ctx context.Context, ownerID uuid.UUID) error {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.ownerLocked = true
	return nil
}

func (s *stubRefundCoreRepoUoW) FindByID(ctx context.Context, id uuid.UUID) (*entity.Payment, error) {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.payment, nil
}

func (s *stubRefundCoreRepoUoW) FindPaymentRefundByIdempotency(ctx context.Context, shopID uuid.UUID, key string) (*entity.PaymentRefund, error) {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return nil, nil
}

func (s *stubRefundCoreRepoUoW) CreatePaymentRefund(ctx context.Context, row *entity.PaymentRefund) error {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.createdRefund = row
	return nil
}

func (s *stubRefundCoreRepoUoW) CancelUnsubmittedRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID, ownerID *uuid.UUID) error {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.cancelled = true
	return nil
}

func (s *stubRefundCoreRepoUoW) UpdatePaymentRefundStatus(ctx context.Context, refundID, shopID, paymentID uuid.UUID, status entity.PaymentRefundStatus, reason string) error {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.statusUpdated = true
	return nil
}

func (s *stubRefundCoreRepoUoW) ReverseRefundAmountAndRecompute(ctx context.Context, paymentID uuid.UUID, amountCents int64) (bool, error) {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.reversed = true
	return true, nil
}

func (s *stubRefundCoreRepoUoW) ReserveRefundPrincipal(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPrincipalReservation, error) {
	if ctx.Value(refundCoreUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.reservation, nil
}

func TestExecuteRefundRequest_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	ownerID := uuid.New()
	ref := "prov-ref-1"

	uow := &fakeRefundCoreUoW{}
	repo := &stubRefundCoreRepoUoW{
		payment: &entity.Payment{
			ID:          paymentID,
			ShopID:      shopID,
			AmountCents: 10000,
			Status:      entity.PaymentStatusSuccess,
			Provider:    entity.PaymentProvider("orange_money"),
			ProviderRef: &ref,
		},
	}

	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	resp, err := uc.executeRefundRequest(ctx, &paymentdto.RefundPaymentRequest{
		PaymentID:      paymentID.String(),
		AmountCents:    5000,
		Reason:         "damaged item",
		IdempotencyKey: "refund-uow-key-1",
	}, &ownerID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || repo.createdRefund == nil || !repo.ownerLocked {
		t.Fatalf("expected refund request to be created with owner lock")
	}
	if uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx path without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

func TestCancelRefundRequest_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	refundID := uuid.New()
	ownerID := uuid.New()

	uow := &fakeRefundCoreUoW{}
	repo := &stubRefundCoreRepoUoW{}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	if err := uc.cancelRefundRequest(ctx, paymentID, refundID, &ownerID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !repo.cancelled || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx cancellation without WithTX (cancelled=%v calls=%d sawTx=%v withTX=%v)", repo.cancelled, uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

func TestReverseRejectedRefundTx_WithUnitOfWork(t *testing.T) {
	uow := &fakeRefundCoreUoW{}
	repo := &stubRefundCoreRepoUoW{}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)

	err := uc.reverseRejectedRefundTx(context.Background(), &entity.PaymentRefund{
		ID:          uuid.New(),
		ShopID:      uuid.New(),
		PaymentID:   uuid.New(),
		AmountCents: 5000,
	}, "provider rejected")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !repo.statusUpdated || !repo.reversed || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx reversal without WithTX (status=%v reversed=%v calls=%d sawTx=%v withTX=%v)", repo.statusUpdated, repo.reversed, uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

func TestReserveRefundPrincipalByOwner_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	expected := &entity.RefundPrincipalReservation{}
	uow := &fakeRefundCoreUoW{}
	repo := &stubRefundCoreRepoUoW{reservation: expected}
	uc := NewRefundPaymentUsecase(repo, nil, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.ReserveRefundPrincipalByOwner(ctx, uuid.New(), uuid.New(), uuid.New())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != expected || uow.calls != 1 || !repo.sawTxCtx || repo.withTXCalled {
		t.Fatalf("expected WithinTx reservation without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, repo.sawTxCtx, repo.withTXCalled)
	}
}

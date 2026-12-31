package disputeusecase

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type lockingOrderRepoV624 struct {
	repository.OrderRepository
	order         *entity.Order
	lockErr       error
	findCalls     int
	lockCalls     int
	lockSawTxCtx  bool
	withTXCalled  bool
}

func (s *lockingOrderRepoV624) WithTX(tx repository.Tx) repository.OrderRepository {
	s.withTXCalled = true
	return s
}

func (s *lockingOrderRepoV624) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	s.findCalls++
	return s.order, nil
}

func (s *lockingOrderRepoV624) FindByIDForUpdate(ctx context.Context, id string) (*entity.Order, error) {
	s.lockCalls++
	if ctx.Value(disputeUoWKey{}) == true {
		s.lockSawTxCtx = true
	}
	if s.lockErr != nil {
		return nil, s.lockErr
	}
	return s.order, nil
}

func TestOpenDisputeUsecase_LocksOrderForUpdateInUoWTx(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	escrowID := uuid.New()

	uow := &fakeDisputeUoW{}
	disputeRepo := &stubDisputeRepoUoW{}
	orderRepo := &lockingOrderRepoV624{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusDelivered),
		},
	}
	escrowRepo := &stubEscrowRepoUoW{
		escrow: &entity.EscrowAccount{
			ID:               escrowID,
			OrderID:          &orderID,
			ShopID:           shopID,
			Status:           entity.EscrowAccountFundsHeld,
			TotalAmountCents: 10000,
			CommissionCents:  500,
		},
	}

	uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.Execute(ctx, &OpenDisputeRequest{
		OrderID:       orderID.String(),
		ShopID:        shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "item damaged",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || disputeRepo.created == nil {
		t.Fatalf("expected dispute to be created")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if orderRepo.lockCalls != 1 {
		t.Fatalf("expected 1 FindByIDForUpdate call, got %d", orderRepo.lockCalls)
	}
	if !orderRepo.lockSawTxCtx {
		t.Fatalf("expected FindByIDForUpdate to receive txCtx")
	}
	if orderRepo.withTXCalled || disputeRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestOpenDisputeUsecase_PropagatesOrderLockError(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	escrowID := uuid.New()
	lockErr := errors.New("order lock timeout")

	uow := &fakeDisputeUoW{}
	disputeRepo := &stubDisputeRepoUoW{}
	orderRepo := &lockingOrderRepoV624{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusDelivered),
		},
		lockErr: lockErr,
	}
	escrowRepo := &stubEscrowRepoUoW{
		escrow: &entity.EscrowAccount{
			ID:               escrowID,
			OrderID:          &orderID,
			ShopID:           shopID,
			Status:           entity.EscrowAccountFundsHeld,
			TotalAmountCents: 10000,
			CommissionCents:  500,
		},
	}

	uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.Execute(ctx, &OpenDisputeRequest{
		OrderID:       orderID.String(),
		ShopID:        shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "item damaged",
	})
	if err == nil {
		t.Fatalf("expected error from FindByIDForUpdate, got nil")
	}
	if !errors.Is(err, lockErr) {
		t.Fatalf("expected error wrapping %v, got %v", lockErr, err)
	}
	if got != nil {
		t.Fatalf("expected nil dispute when order lock fails, got %+v", got)
	}
	if orderRepo.lockCalls != 1 {
		t.Fatalf("expected 1 FindByIDForUpdate call, got %d", orderRepo.lockCalls)
	}
	if escrowRepo.sawTxCtx {
		t.Fatalf("expected escrow lock not to run when order lock fails")
	}
	if disputeRepo.created != nil {
		t.Fatalf("expected dispute not to be created when order lock fails")
	}
}

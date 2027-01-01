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

type v625UoW struct {
	calls int
}

func (u *v625UoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	return fn(ctx)
}

type v625OrderRepo struct {
	repository.OrderRepository
	order              *entity.Order
	findForUpdateCalls int
}

func (r *v625OrderRepo) WithTX(tx repository.Tx) repository.OrderRepository { return r }

func (r *v625OrderRepo) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	return r.order, nil
}

func (r *v625OrderRepo) FindByIDForUpdate(ctx context.Context, id string) (*entity.Order, error) {
	r.findForUpdateCalls++
	return r.order, nil
}

type v625EscrowRepo struct {
	repository.EscrowAccountRepository
	findForUpdateCalls int
	updateCalls        int
}

func (r *v625EscrowRepo) WithTX(tx repository.Tx) repository.EscrowAccountRepository { return r }

func (r *v625EscrowRepo) FindByOrderID(ctx context.Context, orderID string) (*entity.EscrowAccount, error) {
	return nil, nil
}

func (r *v625EscrowRepo) FindByIDForUpdate(ctx context.Context, id string) (*entity.EscrowAccount, error) {
	r.findForUpdateCalls++
	return nil, nil
}

func (r *v625EscrowRepo) Update(ctx context.Context, e *entity.EscrowAccount) error {
	r.updateCalls++
	return nil
}

type v625DisputeRepo struct {
	repository.DisputeRepository
	exists      bool
	createCalls int
	created     *entity.Dispute
}

func (r *v625DisputeRepo) WithTX(tx repository.Tx) repository.DisputeRepository { return r }

func (r *v625DisputeRepo) ExistsByOrderID(ctx context.Context, orderID uuid.UUID) (bool, error) {
	return r.exists, nil
}

func (r *v625DisputeRepo) Create(ctx context.Context, d *entity.Dispute) error {
	r.createCalls++
	r.created = d
	return nil
}

type v625InstallmentEscrowReader struct {
	hasReservation bool
	calls          int
}

func (r *v625InstallmentEscrowReader) HasReservationForOrder(ctx context.Context, orderID uuid.UUID) (bool, error) {
	r.calls++
	return r.hasReservation, nil
}

func TestOpenDisputeUsecase_V625InstallmentOrderSuccess(t *testing.T) {
	for _, status := range []entity.OrderStatus{entity.OrderStatusPending, entity.OrderStatusConfirmed} {
		t.Run(string(status), func(t *testing.T) {
			shopID := uuid.New()
			orderID := uuid.New()

			uow := &v625UoW{}
			orderRepo := &v625OrderRepo{
				order: &entity.Order{
					ID:     orderID.String(),
					ShopID: shopID.String(),
					Status: string(status),
				},
			}
			escrowRepo := &v625EscrowRepo{}
			disputeRepo := &v625DisputeRepo{}
			resReader := &v625InstallmentEscrowReader{hasReservation: true}

			uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).
				WithUnitOfWork(uow).
				WithInstallmentEscrowReader(resReader)

			ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
			got, err := uc.Execute(ctx, &OpenDisputeRequest{
				OrderID:       orderID.String(),
				ShopID:        shopID,
				InitiatorID:   uuid.New(),
				InitiatorRole: entity.InitiatorRole("customer"),
				Reason:        "installment dispute",
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil || disputeRepo.createCalls != 1 || disputeRepo.created == nil {
				t.Fatalf("expected dispute to be created once, got calls=%d dispute=%v", disputeRepo.createCalls, got)
			}
			if orderRepo.findForUpdateCalls != 1 {
				t.Fatalf("expected orders FindByIDForUpdate to be called once, got %d", orderRepo.findForUpdateCalls)
			}
			if escrowRepo.findForUpdateCalls != 0 {
				t.Fatalf("expected escrow FindByIDForUpdate NOT to be called, got %d", escrowRepo.findForUpdateCalls)
			}
			if escrowRepo.updateCalls != 0 {
				t.Fatalf("expected escrow Update NOT to be called, got %d", escrowRepo.updateCalls)
			}
		})
	}
}

func TestOpenDisputeUsecase_V625RejectsWhenNoEscrowAndNoReservation(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()

	orderRepo := &v625OrderRepo{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusPending),
		},
	}
	escrowRepo := &v625EscrowRepo{}
	disputeRepo := &v625DisputeRepo{}
	resReader := &v625InstallmentEscrowReader{hasReservation: false}

	uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).
		WithUnitOfWork(&v625UoW{}).
		WithInstallmentEscrowReader(resReader)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	_, err := uc.Execute(ctx, &OpenDisputeRequest{
		OrderID:       orderID.String(),
		ShopID:        shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "missing escrow",
	})
	if err == nil || err.Error() != "escrow not found for this order" {
		t.Fatalf("expected 'escrow not found for this order', got %v", err)
	}
	if disputeRepo.createCalls != 0 {
		t.Fatalf("expected no dispute created, got %d", disputeRepo.createCalls)
	}
}

func TestOpenDisputeUsecase_V625RejectsActiveDispute(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()

	orderRepo := &v625OrderRepo{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusConfirmed),
		},
	}
	escrowRepo := &v625EscrowRepo{}
	disputeRepo := &v625DisputeRepo{exists: true}
	resReader := &v625InstallmentEscrowReader{hasReservation: true}

	uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).
		WithUnitOfWork(&v625UoW{}).
		WithInstallmentEscrowReader(resReader)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	_, err := uc.Execute(ctx, &OpenDisputeRequest{
		OrderID:       orderID.String(),
		ShopID:        shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "duplicate dispute",
	})
	if !errors.Is(err, ErrActiveDispute) {
		t.Fatalf("expected ErrActiveDispute, got %v", err)
	}
	if disputeRepo.createCalls != 0 {
		t.Fatalf("expected no dispute created, got %d", disputeRepo.createCalls)
	}
}

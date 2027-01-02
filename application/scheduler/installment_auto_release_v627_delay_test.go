package scheduler

import (
	"context"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type v627DelayOrderRepo struct {
	repository.OrderRepository
	orders []*entity.Order
}

func (m *v627DelayOrderRepo) FindAll(ctx context.Context) ([]*entity.Order, error) {
	return m.orders, nil
}

type v627DelayInstallmentRepo struct {
	repository.OrderInstallmentRepository
	byOrder map[string][]*entity.OrderInstallment
}

func (m *v627DelayInstallmentRepo) GetByOrderID(ctx context.Context, orderID string) ([]*entity.OrderInstallment, error) {
	return m.byOrder[orderID], nil
}

type v627DelayDisputeRepo struct {
	repository.DisputeRepository
}

func (m *v627DelayDisputeRepo) ExistsByOrderID(ctx context.Context, orderID uuid.UUID) (bool, error) {
	return false, nil
}

func TestV627_AutoReleaseRefusesMissingOrInvalidDelay(t *testing.T) {
	now := time.Now().UTC()
	delivered := now.AddDate(0, 0, -10)

	order0 := &entity.Order{
		ID:                          uuid.New().String(),
		Status:                      string(entity.OrderStatusDelivered),
		CreatedAt:                   delivered.AddDate(0, 0, -2),
		DeliveredAt:                 &delivered,
		InstallmentReleaseDelayDays: 0,
	}
	order2 := &entity.Order{
		ID:                          uuid.New().String(),
		Status:                      string(entity.OrderStatusDelivered),
		CreatedAt:                   delivered.AddDate(0, 0, -2),
		DeliveredAt:                 &delivered,
		InstallmentReleaseDelayDays: 2,
	}
	order31 := &entity.Order{
		ID:                          uuid.New().String(),
		Status:                      string(entity.OrderStatusDelivered),
		CreatedAt:                   delivered.AddDate(0, 0, -2),
		DeliveredAt:                 &delivered,
		InstallmentReleaseDelayDays: 31,
	}

	orders := []*entity.Order{order0, order2, order31}
	instByOrder := make(map[string][]*entity.OrderInstallment, len(orders))
	for _, o := range orders {
		paidAt := delivered.Add(-24 * time.Hour)
		instByOrder[o.ID] = []*entity.OrderInstallment{
			{
				ID:      uuid.New().String(),
				OrderID: o.ID,
				Status:  entity.InstallmentStatusPaid,
				PaidAt:  &paidAt,
			},
		}
	}

	s := NewInstallmentAutoReleaseScheduler(
		&v627DelayOrderRepo{orders: orders},
		&v627DelayInstallmentRepo{byOrder: instByOrder},
		&v627DelayDisputeRepo{},
		nil,
		nil,
		zerolog.Nop(),
	)

	summary, err := s.RunAutoReleaseWithSummary(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if summary.ReleasedCount != 0 {
		t.Fatalf("expected ReleasedCount == 0, got %d", summary.ReleasedCount)
	}
	if summary.FailedOrderCount != 3 {
		t.Fatalf("expected FailedOrderCount == 3, got %d", summary.FailedOrderCount)
	}
}

func TestV627_AutoReleaseWaitsForConfiguredDelay(t *testing.T) {
	now := time.Now().UTC()
	delivered := now.AddDate(0, 0, -3)
	paidAt := delivered.Add(-24 * time.Hour)

	order := &entity.Order{
		ID:                          uuid.New().String(),
		Status:                      string(entity.OrderStatusDelivered),
		CreatedAt:                   delivered.AddDate(0, 0, -2),
		DeliveredAt:                 &delivered,
		InstallmentReleaseDelayDays: 7,
	}

	s := NewInstallmentAutoReleaseScheduler(
		&v627DelayOrderRepo{orders: []*entity.Order{order}},
		&v627DelayInstallmentRepo{
			byOrder: map[string][]*entity.OrderInstallment{
				order.ID: {
					{
						ID:      uuid.New().String(),
						OrderID: order.ID,
						Status:  entity.InstallmentStatusPaid,
						PaidAt:  &paidAt,
					},
				},
			},
		},
		&v627DelayDisputeRepo{},
		nil,
		nil,
		zerolog.Nop(),
	)

	summary, err := s.RunAutoReleaseWithSummary(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if summary.ReleasedCount != 0 {
		t.Fatalf("expected ReleasedCount == 0, got %d", summary.ReleasedCount)
	}
	if summary.FailedOrderCount != 0 {
		t.Fatalf("expected FailedOrderCount == 0, got %d", summary.FailedOrderCount)
	}
}

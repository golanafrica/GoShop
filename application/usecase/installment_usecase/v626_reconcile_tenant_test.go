package installmentusecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"github.com/google/uuid"
)

type v626ReconcileReader struct {
	payments []*entity.Payment
}

func (r *v626ReconcileReader) FindUnallocatedSucceededPayments(_ context.Context, _ int) ([]*entity.Payment, error) {
	return r.payments, nil
}

type v626PaginatedReconcileReader struct {
	pages         [][]*entity.Payment
	receivedAfter []struct {
		createdAt time.Time
		id        string
		limit     int
	}
	callIndex int
}

func (r *v626PaginatedReconcileReader) FindUnallocatedSucceededPayments(_ context.Context, _ int) ([]*entity.Payment, error) {
	return nil, nil
}

func (r *v626PaginatedReconcileReader) FindUnallocatedSucceededPaymentsAfter(_ context.Context, afterCreatedAt time.Time, afterID string, limit int) ([]*entity.Payment, error) {
	r.receivedAfter = append(r.receivedAfter, struct {
		createdAt time.Time
		id        string
		limit     int
	}{createdAt: afterCreatedAt, id: afterID, limit: limit})
	if r.callIndex >= len(r.pages) {
		return nil, nil
	}
	page := r.pages[r.callIndex]
	r.callIndex++
	return page, nil
}

type v626Processor struct {
	executeFn func(ctx context.Context, req ProcessPaymentRequest) error
}

func (p *v626Processor) Execute(ctx context.Context, req ProcessPaymentRequest) error {
	return p.executeFn(ctx, req)
}

func TestV626_ReconcileInjectsShopTenantPerPayment(t *testing.T) {
	shopA := uuid.New()
	shopB := uuid.New()
	p1 := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      shopA,
		OrderID:     uuid.New(),
		AmountCents: 1000,
		Currency:    "XOF",
		Metadata:    map[string]interface{}{"tranche_num": 1},
	}
	p2 := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      shopB,
		OrderID:     uuid.New(),
		AmountCents: 2000,
		Currency:    "XOF",
		Metadata:    map[string]interface{}{"tranche_num": 2},
	}

	var seenShopIDs []uuid.UUID
	processor := &v626Processor{
		executeFn: func(ctx context.Context, _ ProcessPaymentRequest) error {
			shop, err := tenant.FromContext(ctx)
			if err != nil {
				t.Fatalf("expected tenant in context, got error: %v", err)
			}
			if shop == nil {
				t.Fatalf("expected non-nil shop in context")
			}
			seenShopIDs = append(seenShopIDs, shop.ID)
			return nil
		},
	}

	uc := NewReconcileInstallmentPaymentsUsecase(&v626ReconcileReader{payments: []*entity.Payment{p1, p2}}, nil, processor)
	summary, err := uc.Execute(context.Background(), 50)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if summary.Checked != 2 || summary.Reconciled != 2 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(seenShopIDs) != 2 || seenShopIDs[0] != shopA || seenShopIDs[1] != shopB {
		t.Fatalf("expected shop IDs [%s %s], got %v", shopA, shopB, seenShopIDs)
	}
}

func TestV626_ReconcilePaginatesPastFailingRows(t *testing.T) {
	baseTime := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	p1 := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      uuid.New(),
		OrderID:     uuid.New(),
		AmountCents: 1000,
		Currency:    "XOF",
		CreatedAt:   baseTime,
		Metadata:    map[string]interface{}{"tranche_num": 1},
	}
	p2 := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      uuid.New(),
		OrderID:     uuid.New(),
		AmountCents: 1500,
		Currency:    "XOF",
		CreatedAt:   baseTime.Add(time.Minute),
		Metadata:    map[string]interface{}{"tranche_num": 1},
	}
	p3 := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      uuid.New(),
		OrderID:     uuid.New(),
		AmountCents: 2500,
		Currency:    "XOF",
		CreatedAt:   baseTime.Add(2 * time.Minute),
		Metadata:    map[string]interface{}{"tranche_num": 1},
	}

	reader := &v626PaginatedReconcileReader{
		pages: [][]*entity.Payment{
			{p1, p2},
			{p3},
		},
	}

	processor := &v626Processor{
		executeFn: func(_ context.Context, req ProcessPaymentRequest) error {
			if req.PaymentID == p1.ID.String() || req.PaymentID == p2.ID.String() {
				return errors.New("simulated processing failure")
			}
			return nil
		},
	}

	uc := NewReconcileInstallmentPaymentsUsecase(reader, nil, processor)
	summary, err := uc.Execute(context.Background(), 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(reader.receivedAfter) != 2 {
		t.Fatalf("expected 2 paginated calls, got %d", len(reader.receivedAfter))
	}
	secondCall := reader.receivedAfter[1]
	if !secondCall.createdAt.Equal(p2.CreatedAt) || secondCall.id != p2.ID.String() || secondCall.limit != 2 {
		t.Fatalf("unexpected second cursor: createdAt=%v id=%s limit=%d (want %v, %s, 2)",
			secondCall.createdAt, secondCall.id, secondCall.limit, p2.CreatedAt, p2.ID.String())
	}

	if summary.Checked != 3 || summary.Failed != 2 || summary.Reconciled != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
}

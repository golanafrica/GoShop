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

type v626StubPaymentRepo struct {
	repository.PaymentRepository
	createCalled bool
}

func (m *v626StubPaymentRepo) FindByOrderID(ctx context.Context, orderID uuid.UUID) ([]*entity.Payment, error) {
	return nil, nil
}

func (m *v626StubPaymentRepo) Create(ctx context.Context, payment *entity.Payment) error {
	m.createCalled = true
	return nil
}

type v626StubOrderRepo struct {
	repository.OrderRepository
	order *entity.Order
}

func (m *v626StubOrderRepo) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	return m.order, nil
}

type v626StubEscrowRepo struct {
	repository.EscrowAccountRepository
}

func TestV626_InitiatePaymentRejectsBelowMinFCFA(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()

	paymentRepo := &v626StubPaymentRepo{}
	orderRepo := &v626StubOrderRepo{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusPending),
			Items: []*entity.OrderItem{
				{PriceCents: 5000, Quantity: 1},
			},
		},
	}
	escrowRepo := &v626StubEscrowRepo{}

	uc := NewInitiatePaymentUsecase(paymentRepo, orderRepo, nil, nil, escrowRepo).
		WithMinAmountCents(entity.DefaultMinProviderAmountCents)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	req := &paymentdto.InitiatePaymentRequest{
		OrderID:  orderID.String(),
		Provider: "orange_money",
	}

	resp, err := uc.Execute(ctx, req)
	if err == nil {
		t.Fatalf("expected error for 50 FCFA (5000 cents) order below minimum, got response %+v", resp)
	}
	if paymentRepo.createCalled {
		t.Fatal("expected paymentRepo.Create not to be called when amount is below minimum")
	}
}

func TestV626_InitiatePaymentSanitizesProviderMetadata(t *testing.T) {
	raw := map[string]interface{}{
		"escrow_pending": true,
		"ESCROW_PENDING": true,
		"otp":            "123456",
		"operator":       "orange",
		"payment_url":    "tx-url-123",
	}

	got := entity.SanitizePersistedClientMetadata(raw)

	for _, forbidden := range []string{"escrow_pending", "ESCROW_PENDING", "otp"} {
		if _, exists := got[forbidden]; exists {
			t.Errorf("expected sensitive/internal key %q to be filtered out, but it remained: %+v", forbidden, got)
		}
	}

	if got["operator"] != "orange" {
		t.Errorf("expected operator to be preserved as %q, got %v", "orange", got["operator"])
	}
	if got["payment_url"] != "tx-url-123" {
		t.Errorf("expected payment_url to be preserved, got %v", got["payment_url"])
	}
}

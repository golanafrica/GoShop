package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

type h06StubSQLResult int64

func (r h06StubSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (r h06StubSQLResult) RowsAffected() (int64, error) { return int64(r), nil }

type h06h07CompletableProvider struct {
	code         entity.PaymentProvider
	completeResp *payment.CompletePaymentResponse
	completeErr  error
}

func (p *h06h07CompletableProvider) Code() entity.PaymentProvider {
	return p.code
}

func (p *h06h07CompletableProvider) InitiatePayment(ctx context.Context, req *payment.PaymentRequest) (*payment.PaymentResponse, error) {
	return nil, errors.New("not implemented")
}

func (p *h06h07CompletableProvider) CheckStatus(ctx context.Context, providerRef string) (*payment.PaymentStatus, error) {
	return nil, errors.New("not implemented")
}

func (p *h06h07CompletableProvider) ValidateWebhook(ctx context.Context, payload []byte, signature string) (*payment.WebhookEvent, error) {
	return nil, errors.New("not implemented")
}

func (p *h06h07CompletableProvider) Refund(ctx context.Context, providerRef string, amountCents int64, customerPhone, operator string) error {
	return errors.New("not implemented")
}

func (p *h06h07CompletableProvider) IsAvailable(ctx context.Context) bool {
	return true
}

func (p *h06h07CompletableProvider) CompletePayment(ctx context.Context, paymentIntentID, operatorCode, customerMSISDN, otp string) (*payment.CompletePaymentResponse, error) {
	return p.completeResp, p.completeErr
}

func TestProcessWebhookUsecase_H06_RejectsMissingAmountOnSuccess(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockTxManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	mockDB := mockrepo.NewMockDBExecutor(ctrl)
	mockShopRepo := mockrepo.NewMockShopRepository(ctrl)

	uc := paymentusecase.NewProcessWebhookUsecase(
		mockPaymentRepo,
		mockRegistry,
		mockTxManager,
		mockDB,
		mockShopRepo,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	p := createProcessingPayment(shop.ID, 100000)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		ValidateWebhook(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&payment.WebhookEvent{
			ExternalID:  "evt-h06-001",
			ProviderRef: "prov-h06-001",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 0,
		}, nil)

	mockDB.EXPECT().
		ExecContext(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(h06StubSQLResult(1), nil).
		AnyTimes()

	mockPaymentRepo.EXPECT().
		FindByProviderRef(gomock.Any(), entity.ProviderYengaPay, gomock.Any()).
		Return(p, nil).
		AnyTimes()

	mockShopRepo.EXPECT().
		FindByID(gomock.Any(), shop.ID).
		Return(shop, nil)

	mockTxManager.EXPECT().
		BeginTx(gomock.Any()).
		Return(mockTx, nil)

	mockTx.EXPECT().
		Rollback().
		Return(nil).
		AnyTimes()

	mockPaymentRepo.EXPECT().
		WithTX(mockTx).
		Return(mockPaymentRepo).
		AnyTimes()

	mockPaymentRepo.EXPECT().
		FindByProviderRefForUpdate(gomock.Any(), entity.ProviderYengaPay, gomock.Any()).
		Return(p, nil)

	err := uc.Execute(ctx, entity.ProviderYengaPay, []byte(`{"status":"SUCCESS"}`), "valid-sig")

	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation), "expected error wrapping ErrWebhookValidation, got: %v", err)
}

func TestCompletePaymentUsecase_H07_PreservesProviderRefAndRecordsTransactionID(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewCompletePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	providerRef := "intent-123"
	phone := "70000000"
	p := &entity.Payment{
		ID:            uuid.New(),
		ShopID:        shop.ID,
		OrderID:       uuid.New(),
		Provider:      entity.ProviderYengaPay,
		Status:        entity.PaymentStatusProcessing,
		AmountCents:   100000,
		ProviderRef:   &providerRef,
		CustomerPhone: &phone,
		Metadata: map[string]interface{}{
			"operator": "ORANGE",
			"flow":     "TWO_STEP",
		},
	}

	completable := &h06h07CompletableProvider{
		code: entity.ProviderYengaPay,
		completeResp: &payment.CompletePaymentResponse{
			Status:        "DONE",
			TransactionID: "txn-456",
			Amount:        1000,
		},
	}

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), p.ID).
		Return(p, nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(completable, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil).
		AnyTimes()

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), p.OrderID.String()).
		Return(&entity.Order{
			ID:     p.OrderID.String(),
			ShopID: shop.ID.String(),
			Status: string(entity.OrderStatusConfirmed),
		}, nil).
		AnyTimes()

	mockOrderRepo.EXPECT().
		UpdateStatus(gomock.Any(), p.OrderID, string(entity.OrderStatusConfirmed)).
		Return(nil).
		AnyTimes()

	mockEscrowRepo.EXPECT().
		FindByOrderID(gomock.Any(), p.OrderID.String()).
		Return(nil, errors.New("not found")).
		AnyTimes()

	mockEscrowRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil).
		AnyTimes()

	_, err := uc.Execute(ctx, &paymentdto.CompletePaymentRequest{
		PaymentID: p.ID.String(),
		OTP:       "123456",
	})

	assert.NoError(t, err)
	assert.Equal(t, "intent-123", *p.ProviderRef)
	assert.Equal(t, "intent-123", p.Metadata["provider_intent_id"])
	assert.Equal(t, "txn-456", p.Metadata["provider_transaction_id"])
}

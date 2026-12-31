package paymentusecase_test

import (
	"context"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type stubInstallmentPaymentProcessor struct {
	calls       int
	shopID      string
	orderID     string
	trancheNum  int
	paymentID   string
	paymentRef  string
	amountCents int64
	err         error
}

func (s *stubInstallmentPaymentProcessor) ProcessConfirmedInstallmentPayment(
	_ context.Context,
	shopID, orderID string,
	trancheNum int,
	paymentID, paymentRef string,
	amountCents int64,
) error {
	s.calls++
	s.shopID = shopID
	s.orderID = orderID
	s.trancheNum = trancheNum
	s.paymentID = paymentID
	s.paymentRef = paymentRef
	s.amountCents = amountCents
	return s.err
}

func TestProcessWebhook_RoutesConfirmedInstallmentWithoutEscrow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	db := mockrepo.NewMockDBExecutor(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	processor := &stubInstallmentPaymentProcessor{}

	uc := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil, escrowRepo, orderRepo,
	).WithUnitOfWork(fakeWebhookUOW{}).WithInstallmentProcessor(processor)

	shop := createTestShopPayment()
	ctx := tenant.WithTenant(context.Background(), shop)

	orderID := uuid.New()
	provRef := "prov-v624-inst-wh"
	refType := "installment"
	refID := uuid.New().String()
	paymentEntity := &entity.Payment{
		ID:            uuid.New(),
		ShopID:        shop.ID,
		OrderID:       orderID,
		Provider:      entity.ProviderOrangeMoney,
		ProviderRef:   &provRef,
		Status:        entity.PaymentStatusPending,
		AmountCents:   5000,
		ReferenceType: &refType,
		ReferenceID:   &refID,
		Metadata: map[string]interface{}{
			"tranche_num": 2,
		},
	}

	event := &payment.WebhookEvent{
		EventType:   "payment.success",
		ExternalID:  "ext-v624-inst-wh",
		ProviderRef: provRef,
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 5000,
	}

	registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
	provider.EXPECT().ValidateWebhook(gomock.Any(), []byte("{}"), "sig").Return(event, nil)
	expectDBExecAny(db)

	paymentRepo.EXPECT().
		FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).
		Return(paymentEntity, nil)
	paymentRepo.EXPECT().
		FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).
		Return(paymentEntity, nil)
	paymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)
	shopRepo.EXPECT().
		FindByID(gomock.Any(), shop.ID).
		Return(shop, nil)

	// Installment payments must NOT create classic escrow
	escrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

	err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")

	require.NoError(t, err)
	assert.Equal(t, 1, processor.calls)
	assert.Equal(t, shop.ID.String(), processor.shopID)
	assert.Equal(t, orderID.String(), processor.orderID)
	assert.Equal(t, 2, processor.trancheNum)
	assert.Equal(t, paymentEntity.ID.String(), processor.paymentID)
	assert.Equal(t, provRef, processor.paymentRef)
	assert.Equal(t, int64(5000), processor.amountCents)
}

func TestCheckPaymentStatus_RoutesConfirmedInstallmentWithoutEscrow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	processor := &stubInstallmentPaymentProcessor{}

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		mockEscrowRepo,
		nil,
	).WithUnitOfWork(fakeWebhookUOW{}).WithInstallmentProcessor(processor)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	refType := "installment"
	refID := uuid.New().String()
	provRef := "prov-v624-inst-poll"
	processingPayment := createProcessingPayment(shop.ID, 5000)
	processingPayment.ProviderRef = &provRef
	processingPayment.ReferenceType = &refType
	processingPayment.ReferenceID = &refID
	processingPayment.Metadata = map[string]interface{}{
		"tranche_num": 1,
	}

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)
	mockRegistry.EXPECT().
		Get(processingPayment.Provider).
		Return(mockProvider, nil)
	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), provRef).
		Return(&payment.PaymentStatus{
			ProviderRef: provRef,
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 5000,
		}, nil)
	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	// Installment payments must NOT create classic escrow or confirm order directly
	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
	mockOrderRepo.EXPECT().UpdateStatus(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, processingPayment.ID.String())

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, entity.PaymentStatusSuccess, resp.Status)
	assert.Equal(t, 1, processor.calls)
	assert.Equal(t, shop.ID.String(), processor.shopID)
	assert.Equal(t, processingPayment.OrderID.String(), processor.orderID)
	assert.Equal(t, 1, processor.trancheNum)
	assert.Equal(t, processingPayment.ID.String(), processor.paymentID)
	assert.Equal(t, provRef, processor.paymentRef)
	assert.Equal(t, int64(5000), processor.amountCents)
}

package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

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

// ============================================================
// PR #220 : InitiatePayment — guards P0
// ============================================================

func TestInitiatePayment_BlocksPendingReconciliationRetry(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, nil, mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	assert.NoError(t, err)

	orderID := uuid.New()
	order := attachTestShop(ctx, createTestOrderWithItems(orderID.String(), 10000))
	req := createValidInitiateRequest(orderID.String())

	existing := createPendingPayment(shop.ID, 10000)
	existing.OrderID = orderID
	existing.Metadata = map[string]interface{}{
		"reconciliation_required": true,
	}

	mockOrderRepo.EXPECT().FindByID(gomock.Any(), orderID.String()).Return(order, nil)
	mockPaymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderID).Return([]*entity.Payment{existing}, nil)

	resp, execErr := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	assert.Error(t, execErr)
	assert.Contains(t, execErr.Error(), "awaiting reconciliation")
}

func TestInitiatePayment_BlocksPendingActivePayment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, nil, mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	assert.NoError(t, err)

	orderID := uuid.New()
	order := attachTestShop(ctx, createTestOrderWithItems(orderID.String(), 10000))
	req := createValidInitiateRequest(orderID.String())

	existing := createPendingPayment(shop.ID, 10000)
	existing.OrderID = orderID

	mockOrderRepo.EXPECT().FindByID(gomock.Any(), orderID.String()).Return(order, nil)
	mockPaymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderID).Return([]*entity.Payment{existing}, nil)

	resp, execErr := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	assert.Error(t, execErr)
	assert.Contains(t, execErr.Error(), "already has an active payment")
}

func TestInitiatePayment_RejectsCrossTenantOrder(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, nil, mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New()
	order := createTestOrderWithItems(orderID.String(), 10000)
	order.ShopID = uuid.New().String() // Autre boutique
	req := createValidInitiateRequest(orderID.String())

	mockOrderRepo.EXPECT().FindByID(gomock.Any(), orderID.String()).Return(order, nil)

	resp, execErr := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	assert.Error(t, execErr)
	assert.Contains(t, execErr.Error(), "order does not belong to shop")
}

func TestInitiatePayment_StripsOTPAndPINFromPersistedMetadata(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, nil, mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New()
	order := attachTestShop(ctx, createTestOrderWithItems(orderID.String(), 10000))
	req := createValidInitiateRequest(orderID.String())
	req.Metadata = map[string]interface{}{
		"otp":      "123456",
		"pin":      "9999",
		"operator": "ORANGE_BF",
	}

	var persisted *entity.Payment

	mockOrderRepo.EXPECT().FindByID(gomock.Any(), orderID.String()).Return(order, nil)
	mockPaymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderID).Return([]*entity.Payment{}, nil)
	mockRegistry.EXPECT().GetAvailable(gomock.Any(), req.Provider).Return(mockProvider, nil)
	mockPaymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		persisted = p
		return nil
	})
	mockProvider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).Return(&payment.PaymentResponse{
		ProviderRef: "YP-REF-1",
		Status:      entity.PaymentStatusProcessing,
	}, nil)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	resp, execErr := uc.Execute(ctx, req)
	assert.NoError(t, execErr)
	assert.NotNil(t, resp)
	assert.NotNil(t, persisted)
	_, hasOTP := persisted.Metadata["otp"]
	_, hasPIN := persisted.Metadata["pin"]
	assert.False(t, hasOTP, "otp must never be persisted in payment metadata")
	assert.False(t, hasPIN, "pin must never be persisted in payment metadata")
	assert.Equal(t, "ORANGE_BF", persisted.Metadata["operator"])
}

// ============================================================
// PR #221 : ProcessWebhook — validation montant & devise
// ============================================================

func TestProcessWebhook_RejectsAmountMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	db := mockrepo.NewMockDBExecutor(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil, nil, nil,
	)

	ctx := context.Background()
	shop := createTestShopPayment()

	provRef := "prov-amt-1"
	paymentEntity := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      shop.ID,
		OrderID:     uuid.New(),
		Provider:    entity.ProviderOrangeMoney,
		ProviderRef: &provRef,
		AmountCents: 10000,
		Currency:    entity.CurrencyXOF,
		Status:      entity.PaymentStatusProcessing,
	}

	event := &payment.WebhookEvent{
		EventType:   "payment.success",
		ExternalID:  "ext-amt-1",
		ProviderRef: provRef,
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 5000, // Mismatch: attendu 10000
	}

	registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
	provider.EXPECT().ValidateWebhook(ctx, []byte("{}"), "sig").Return(event, nil)
	expectDBExecAny(db)
	paymentRepo.EXPECT().FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shop.ID).Return(shop, nil)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)

	err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation))
	assert.Contains(t, err.Error(), "amount mismatch")
}

func TestProcessWebhook_RejectsCurrencyMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	db := mockrepo.NewMockDBExecutor(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil, nil, nil,
	)

	ctx := context.Background()
	shop := createTestShopPayment()

	provRef := "prov-cur-1"
	paymentEntity := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      shop.ID,
		OrderID:     uuid.New(),
		Provider:    entity.ProviderOrangeMoney,
		ProviderRef: &provRef,
		AmountCents: 10000,
		Currency:    entity.CurrencyXOF,
		Status:      entity.PaymentStatusProcessing,
	}

	event := &payment.WebhookEvent{
		EventType:   "payment.success",
		ExternalID:  "ext-cur-1",
		ProviderRef: provRef,
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 10000,
		Metadata: map[string]interface{}{
			"currency": "EUR", // Mismatch: attendu XOF
		},
	}

	registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
	provider.EXPECT().ValidateWebhook(ctx, []byte("{}"), "sig").Return(event, nil)
	expectDBExecAny(db)
	paymentRepo.EXPECT().FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shop.ID).Return(shop, nil)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)

	err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation))
	assert.Contains(t, err.Error(), "currency mismatch")
}

// ============================================================
// PR #222 : CheckPaymentStatus — ShopID & escrow_created après Create
// ============================================================

func TestCheckPaymentStatus_RejectsCrossTenantPayment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, mockEscrowRepo, nil,
	)

	ctx := createTestContextForPayment()
	otherShopPayment := createProcessingPayment(uuid.New(), 10000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), otherShopPayment.ID).Return(otherShopPayment, nil)

	resp, err := uc.Execute(ctx, otherShopPayment.ID.String())
	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "payment does not belong to current shop")
}

func TestCheckPaymentStatus_EscrowCreatedNotSetWhenCreateFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo, mockOrderRepo, mockRegistry, mockEscrowRepo, nil,
	)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	assert.NoError(t, err)

	paymentEntity := createProcessingPayment(shop.ID, 10000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), paymentEntity.ID).Return(paymentEntity, nil)
	mockRegistry.EXPECT().Get(paymentEntity.Provider).Return(mockProvider, nil)
	mockProvider.EXPECT().CheckStatus(gomock.Any(), *paymentEntity.ProviderRef).Return(&payment.PaymentStatus{
		ProviderRef: *paymentEntity.ProviderRef,
		Status:      entity.PaymentStatusSuccess,
	}, nil)
	mockOrderRepo.EXPECT().UpdateStatus(gomock.Any(), paymentEntity.OrderID.String(), string(entity.OrderStatusConfirmed)).Return(nil).AnyTimes()
	mockEscrowRepo.EXPECT().FindByOrderID(gomock.Any(), paymentEntity.OrderID.String()).Return(nil, errors.New("not found"))
	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("db insert failed"))
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		if p.Metadata != nil {
			created, _ := p.Metadata["escrow_created"].(bool)
			assert.False(t, created, "escrow_created must not be true when escrowRepo.Create fails")
		}
		return nil
	}).MinTimes(1)

	resp, execErr := uc.Execute(ctx, paymentEntity.ID.String())
	assert.NoError(t, execErr)
	assert.NotNil(t, resp)
	assert.Equal(t, true, paymentEntity.Metadata["escrow_pending"])
	created, _ := paymentEntity.Metadata["escrow_created"].(bool)
	assert.False(t, created)
}

// ============================================================
// PR #223 : CompletePayment — ErrPaymentInitUnknown laisse PROCESSING
// ============================================================

func TestCompletePayment_LeavesProcessingOnUnknownError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProv := newMockProviderAndCompletable(ctrl)

	uc := paymentusecase.NewCompletePaymentUsecase(
		mockPaymentRepo, nil, mockRegistry, nil, nil,
	)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	assert.NoError(t, err)

	paymentEntity := createProcessingPayment(shop.ID, 10000)
	phone := "+22670123456"
	paymentEntity.CustomerPhone = &phone
	paymentEntity.Metadata = map[string]interface{}{
		"operator": "ORANGE_BF",
	}

	req := createValidCompleteRequest(paymentEntity.ID.String())

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), paymentEntity.ID).Return(paymentEntity, nil)
	mockRegistry.EXPECT().Get(paymentEntity.Provider).Return(mockProv, nil).AnyTimes()
	mockRegistry.EXPECT().GetAvailable(gomock.Any(), paymentEntity.Provider).Return(mockProv, nil).AnyTimes()
	mockProv.EXPECT().CompletePayment(
		gomock.Any(),
		*paymentEntity.ProviderRef,
		gomock.Any(),
		gomock.Any(),
		req.OTP,
	).Return(nil, &payment.ErrPaymentInitUnknown{
		HTTPStatus: 504,
		Cause:      errors.New("gateway timeout"),
	})

	var updated *entity.Payment
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		updated = p
		return nil
	})

	resp, execErr := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	assert.Error(t, execErr)
	assert.Contains(t, execErr.Error(), "reconciliation required")
	assert.NotNil(t, updated)
	assert.Equal(t, entity.PaymentStatusProcessing, updated.Status)
	assert.Equal(t, true, updated.Metadata["reconciliation_required"])
	assert.NotEmpty(t, updated.Metadata["last_complete_error"])
}

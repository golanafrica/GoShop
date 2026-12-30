package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type conditionalOrderRepoMock struct {
	*mockrepo.MockOrderRepository
	updateOrderIfStatusFn   func(ctx context.Context, order *entity.Order, expectedStatuses ...entity.OrderStatus) error
	updateStatusIfCurrentFn func(ctx context.Context, orderID uuid.UUID, newStatus string, allowedCurrentStatuses ...string) error
}

var _ repository.ConditionalOrderStatusUpdater = (*conditionalOrderRepoMock)(nil)

func (m *conditionalOrderRepoMock) UpdateOrderIfStatus(ctx context.Context, order *entity.Order, expectedStatuses ...entity.OrderStatus) error {
	if m.updateOrderIfStatusFn != nil {
		return m.updateOrderIfStatusFn(ctx, order, expectedStatuses...)
	}
	return nil
}

func (m *conditionalOrderRepoMock) UpdateStatusIfCurrent(ctx context.Context, orderID uuid.UUID, newStatus string, allowedCurrentStatuses ...string) error {
	if m.updateStatusIfCurrentFn != nil {
		return m.updateStatusIfCurrentFn(ctx, orderID, newStatus, allowedCurrentStatuses...)
	}
	return nil
}

// V622-05: Rejects success status when provider currency differs from payment currency.
func TestCheckPaymentStatus_RejectsCurrencyMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockCommissionRateRepo := mockrepo.NewMockCommissionRateRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		mockEscrowRepo,
		mockCommissionRateRepo,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	processingPayment := createProcessingPayment(shop.ID, 10000)
	processingPayment.Currency = "XOF"

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentStatus{
			ProviderRef: "TXN-V622-CURR",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 10000,
			Metadata: map[string]interface{}{
				"currency": "USD",
			},
		}, nil)

	mockOrderRepo.EXPECT().UpdateStatus(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, processingPayment.ID.String())

	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "currency mismatch")
}

// V622-08: Persists distinct recovered provider_ref even when status is unchanged, and propagates update errors.
func TestCheckPaymentStatus_PersistsDistinctRecoveredProviderRefAndPropagatesError(t *testing.T) {
	t.Run("persists recovered distinct provider_ref", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
		mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
		mockProvider := mockusecase.NewMockProvider(ctrl)
		mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

		uc := paymentusecase.NewCheckPaymentStatusUsecase(
			mockPaymentRepo,
			mockOrderRepo,
			mockRegistry,
			mockEscrowRepo,
			nil,
		)

		ctx := createTestContextForPayment()
		shop, _ := tenant.FromContext(ctx)

		processingPayment := createProcessingPayment(shop.ID, 10000)
		processingPayment.ProviderRef = nil

		mockPaymentRepo.EXPECT().
			FindByID(gomock.Any(), processingPayment.ID).
			Return(processingPayment, nil)

		mockRegistry.EXPECT().
			Get(entity.ProviderYengaPay).
			Return(mockProvider, nil)

		mockProvider.EXPECT().
			CheckStatus(gomock.Any(), processingPayment.ID.String()).
			Return(&payment.PaymentStatus{
				ProviderRef: "YP-REAL-999",
				Status:      entity.PaymentStatusProcessing,
				AmountCents: 10000,
			}, nil)

		var updatedPayment *entity.Payment
		mockPaymentRepo.EXPECT().
			Update(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, p *entity.Payment) error {
				updatedPayment = p
				return nil
			})

		resp, err := uc.Execute(ctx, processingPayment.ID.String())

		require.NoError(t, err)
		require.NotNil(t, resp)
		require.NotNil(t, updatedPayment)
		require.NotNil(t, updatedPayment.ProviderRef)
		assert.Equal(t, "YP-REAL-999", *updatedPayment.ProviderRef)
		assert.NotEqual(t, processingPayment.ID.String(), *updatedPayment.ProviderRef)
		assert.Equal(t, "YP-REAL-999", resp.ProviderRef)
	})

	t.Run("propagates paymentRepo.Update error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
		mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
		mockProvider := mockusecase.NewMockProvider(ctrl)
		mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

		uc := paymentusecase.NewCheckPaymentStatusUsecase(
			mockPaymentRepo,
			mockOrderRepo,
			mockRegistry,
			mockEscrowRepo,
			nil,
		)

		ctx := createTestContextForPayment()
		shop, _ := tenant.FromContext(ctx)

		processingPayment := createProcessingPayment(shop.ID, 10000)
		processingPayment.ProviderRef = nil

		mockPaymentRepo.EXPECT().
			FindByID(gomock.Any(), processingPayment.ID).
			Return(processingPayment, nil)

		mockRegistry.EXPECT().
			Get(entity.ProviderYengaPay).
			Return(mockProvider, nil)

		mockProvider.EXPECT().
			CheckStatus(gomock.Any(), processingPayment.ID.String()).
			Return(&payment.PaymentStatus{
				ProviderRef: "YP-REAL-999",
				Status:      entity.PaymentStatusProcessing,
				AmountCents: 10000,
			}, nil)

		updateErr := errors.New("db write error")
		mockPaymentRepo.EXPECT().
			Update(gomock.Any(), gomock.Any()).
			Return(updateErr)

		resp, err := uc.Execute(ctx, processingPayment.ID.String())

		assert.Error(t, err)
		assert.Nil(t, resp)
		assert.True(t, errors.Is(err, updateErr))
		assert.Contains(t, err.Error(), "failed to persist recovered provider_ref")
	})
}
type fakeWebhookUOW struct{}
func (fakeWebhookUOW) WithinTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

// V622-04: ensureOrderConfirmed uses ConditionalOrderStatusUpdater.UpdateOrderIfStatus instead of UpdateOrder.
func TestProcessWebhook_EnsureOrderConfirmed_UsesConditionalUpdater(t *testing.T) {
	t.Run("calls UpdateOrderIfStatus with pending and pending_confirmation", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		registry := mockusecase.NewMockPaymentRegistry(ctrl)
		db := mockrepo.NewMockDBExecutor(ctrl)
		shopRepo := mockrepo.NewMockShopRepository(ctrl)
		provider := mockusecase.NewMockProvider(ctrl)
		txManager := mockrepo.NewMockTxManager(ctrl)
		baseOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
		escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
		
		var capturedStatuses []entity.OrderStatus
		updateIfStatusCalled := false
		orderRepo := &conditionalOrderRepoMock{
			MockOrderRepository: baseOrderRepo,
			updateOrderIfStatusFn: func(_ context.Context, _ *entity.Order, expectedStatuses ...entity.OrderStatus) error {
				updateIfStatusCalled = true
				capturedStatuses = append([]entity.OrderStatus(nil), expectedStatuses...)
				return nil
			},
		}

		uc := paymentusecase.NewProcessWebhookUsecase(
			paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil,escrowRepo, orderRepo,
		).WithUnitOfWork(fakeWebhookUOW{})

		shop := createTestShopPayment()
		ctx := tenant.WithTenant(context.Background(), shop)

		orderID := uuid.New()
		provRef := "prov-v622-04"
		paymentEntity := &entity.Payment{
			ID:          uuid.New(),
			ShopID:      shop.ID,
			OrderID:     orderID,
			Provider:    entity.ProviderOrangeMoney,
			ProviderRef: &provRef,
			Status:      entity.PaymentStatusPending,
			AmountCents: 10000,
		}

		order := &entity.Order{
			ID:     orderID.String(),
			ShopID: shop.ID.String(),
			Status: string(entity.OrderStatusPending),
		}

		event := &payment.WebhookEvent{
			EventType:   "payment.success",
			ExternalID:  "ext-v622-04-ok",
			ProviderRef: provRef,
			Status:      entity.PaymentStatusSuccess, AmountCents: 10000,
		}

		registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
		provider.EXPECT().ValidateWebhook(gomock.Any(), []byte("{}"), "sig").Return(event, nil)
		expectDBExecAny(db)

		paymentRepo.EXPECT().
			FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).
			Return(paymentEntity, nil)
		paymentRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)
				escrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
				paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
		
		shopRepo.EXPECT().
			FindByID(gomock.Any(), shop.ID).
			Return(shop, nil)

		baseOrderRepo.EXPECT().
			FindByID(gomock.Any(), orderID.String()).
			Return(order, nil)

		baseOrderRepo.EXPECT().
			UpdateOrder(gomock.Any(), gomock.Any()).
			Times(0)

		err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")

		require.NoError(t, err)
		assert.True(t, updateIfStatusCalled)
		assert.Equal(t, []entity.OrderStatus{entity.OrderStatusPending, entity.OrderStatusPendingConfirmation}, capturedStatuses)
	})

	t.Run("propagates ErrOrderStatusConflict", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		registry := mockusecase.NewMockPaymentRegistry(ctrl)
		db := mockrepo.NewMockDBExecutor(ctrl)
		shopRepo := mockrepo.NewMockShopRepository(ctrl)
		provider := mockusecase.NewMockProvider(ctrl)
		txManager := mockrepo.NewMockTxManager(ctrl)
		baseOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
		escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
		
		orderRepo := &conditionalOrderRepoMock{
			MockOrderRepository: baseOrderRepo,
			updateOrderIfStatusFn: func(_ context.Context, _ *entity.Order, _ ...entity.OrderStatus) error {
				return repository.ErrOrderStatusConflict
			},
		}

		uc := paymentusecase.NewProcessWebhookUsecase(
			paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil, escrowRepo, orderRepo,
		).WithUnitOfWork(fakeWebhookUOW{})

		shop := createTestShopPayment()
		ctx := tenant.WithTenant(context.Background(), shop)

		orderID := uuid.New()
		provRef := "prov-v622-04-conflict"
		paymentEntity := &entity.Payment{
			ID:          uuid.New(),
			ShopID:      shop.ID,
			OrderID:     orderID,
			Provider:    entity.ProviderOrangeMoney,
			ProviderRef: &provRef,
			Status:      entity.PaymentStatusPending,
		AmountCents: 10000,
		}

		order := &entity.Order{
			ID:     orderID.String(),
			ShopID: shop.ID.String(),
			Status: string(entity.OrderStatusPending),
		}

		event := &payment.WebhookEvent{
			EventType:   "payment.success",
			ExternalID:  "ext-v622-04-conflict",
			ProviderRef: provRef,
			Status:      entity.PaymentStatusSuccess, AmountCents: 10000,
		}

		registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
		provider.EXPECT().ValidateWebhook(gomock.Any(), []byte("{}"), "sig").Return(event, nil)
		expectDBExecAny(db)

		paymentRepo.EXPECT().
			FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).
			Return(paymentEntity, nil)
		paymentRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)
				escrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
				paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
		
		shopRepo.EXPECT().
			FindByID(gomock.Any(), shop.ID).
			Return(shop, nil)

		baseOrderRepo.EXPECT().
			FindByID(gomock.Any(), orderID.String()).
			Return(order, nil)

		baseOrderRepo.EXPECT().
			UpdateOrder(gomock.Any(), gomock.Any()).
			Times(0)

		err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")

		assert.Error(t, err)
		assert.True(t, errors.Is(err, repository.ErrOrderStatusConflict))
	})
}

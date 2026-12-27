package orderusecase_test

import (
	"context"
	"database/sql"
	"testing"

	orderusecase "Goshop/application/usecase/order_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"
	mockservice "Goshop/mocks/service"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

type uowTxCtxKey struct{}

type spyUoW struct {
	called int
	txVal  string
}

func (s *spyUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	s.called++
	txCtx := context.WithValue(ctx, uowTxCtxKey{}, s.txVal)
	return fn(txCtx)
}

func assertTxCtx(t *testing.T, ctx context.Context, expected string) {
	t.Helper()
	got, _ := ctx.Value(uowTxCtxKey{}).(string)
	assert.Equal(t, expected, got, "expected repository call to receive txCtx from UnitOfWork.WithinTx")
}

func TestAcceptOrderUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	productRepo := mockrepo.NewMockProductRepository(ctrl)
	notifService := mockservice.NewMockNotificationService(ctrl)
	uow := &spyUoW{txVal: "accept-tx"}

	uc := orderusecase.NewAcceptOrderUsecase(orderRepo, productRepo, notifService, nil).
		WithUnitOfWork(uow)

	shop := createTestShopForOrder()
	ctx := tenant.WithTenant(context.Background(), shop)
	order := createCashOrder(string(entity.OrderStatusPendingConfirmation))
	order.ID = uuid.New().String()

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Order, error) {
			assertTxCtx(t, callCtx, "accept-tx")
			return order, nil
		},
	)
	orderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, o *entity.Order) error {
			assertTxCtx(t, callCtx, "accept-tx")
			return nil
		},
	)
	notifService.EXPECT().NotifyOrderStatusChange(gomock.Any(), gomock.Any(), order.CustomerID, shop.ID).Return(nil).AnyTimes()

	res, err := uc.Execute(ctx, order.ID)

	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, 1, uow.called)
	assert.Equal(t, string(entity.OrderStatusConfirmed), res.Status)
}

func TestRejectOrderUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	productRepo := mockrepo.NewMockProductRepository(ctrl)
	notifService := mockservice.NewMockNotificationService(ctrl)
	uow := &spyUoW{txVal: "reject-tx"}

	uc := orderusecase.NewRejectOrderUsecase(orderRepo, productRepo, notifService, nil).
		WithUnitOfWork(uow)

	shop := createTestShopForOrder()
	ctx := tenant.WithTenant(context.Background(), shop)
	order := createCashOrder(string(entity.OrderStatusPendingConfirmation))
	order.ID = uuid.New().String()

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Order, error) {
			assertTxCtx(t, callCtx, "reject-tx")
			return order, nil
		},
	)
	product := &entity.Product{ID: "product-1", Stock: 10}
	productRepo.EXPECT().FindByID(gomock.Any(), "product-1").DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Product, error) {
			assertTxCtx(t, callCtx, "reject-tx")
			return product, nil
		},
	)
	productRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, p *entity.Product) (*entity.Product, error) {
			assertTxCtx(t, callCtx, "reject-tx")
			return p, nil
		},
	)
	orderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, o *entity.Order) error {
			assertTxCtx(t, callCtx, "reject-tx")
			return nil
		},
	)
	notifService.EXPECT().NotifyOrderStatusChange(gomock.Any(), gomock.Any(), order.CustomerID, shop.ID).Return(nil).AnyTimes()
	notifService.EXPECT().NotifyClientOrderRejected(gomock.Any(), gomock.Any(), "", "rupture").DoAndReturn(
		func(callCtx context.Context, o *entity.Order, customerID, reason string) error {
			assert.Nil(t, callCtx.Value(uowTxCtxKey{}), "NotifyClientOrderRejected must run post-commit with non-tx ctx")
			return nil
			},
	)
	
	res, err := uc.Execute(ctx, order.ID, "rupture")

	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, 1, uow.called)
	assert.Equal(t, string(entity.OrderStatusCancelled), res.Status)
}

func TestCancelOrderUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	productRepo := mockrepo.NewMockProductRepository(ctrl)
	notifService := mockservice.NewMockNotificationService(ctrl)
	uow := &spyUoW{txVal: "cancel-tx"}

	uc := orderusecase.NewCancelOrderUsecase(orderRepo, productRepo, notifService, nil).
		WithUnitOfWork(uow)

	shop := createTestShopForOrder()
	ctx := tenant.WithTenant(context.Background(), shop)
	order := createTestOrder(string(entity.OrderStatusPending))
	order.PaymentMethod = string(entity.PaymentMethodMobileMoney)

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Order, error) {
			assertTxCtx(t, callCtx, "cancel-tx")
			return order, nil
		},
	)
	orderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, o *entity.Order) error {
			assertTxCtx(t, callCtx, "cancel-tx")
			return nil
		},
	)

	res, err := uc.Execute(ctx, order.ID)

	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, 1, uow.called)
	assert.Equal(t, string(entity.OrderStatusCancelled), res.Status)
}

func TestOutForDeliveryUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	notifService := mockservice.NewMockNotificationService(ctrl)
	uow := &spyUoW{txVal: "ofd-tx"}

	uc := orderusecase.NewOutForDeliveryUsecase(orderRepo, nil, notifService).
		WithUnitOfWork(uow)

	shop := createTestShopForOrder()
	ctx := tenant.WithTenant(context.Background(), shop)
	order := createCashOrder(string(entity.OrderStatusConfirmed))
	order.ID = uuid.New().String()

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Order, error) {
			assertTxCtx(t, callCtx, "ofd-tx")
			return order, nil
		},
	)
	orderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, o *entity.Order) error {
			assertTxCtx(t, callCtx, "ofd-tx")
			return nil
		},
	)
	notifService.EXPECT().NotifyOrderStatusChange(gomock.Any(), gomock.Any(), order.CustomerID, shop.ID).Return(nil).AnyTimes()

	res, err := uc.Execute(ctx, order.ID)

	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, 1, uow.called)
	assert.Equal(t, string(entity.OrderStatusOutForDelivery), res.Status)
}

func TestDeliverOrderUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	walletTxnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	notifService := mockservice.NewMockNotificationService(ctrl)
	disputeRepo := mockrepo.NewMockDisputeRepository(ctrl)
	uow := &spyUoW{txVal: "deliver-tx"}

	uc := orderusecase.NewDeliverOrderUsecase(
		orderRepo, paymentRepo, shopRepo, escrowRepo,
		walletRepo, walletTxnRepo, notifService, nil, disputeRepo,
	).WithUnitOfWork(uow)

	shop := createTestShopForOrder()
	ctx := tenant.WithTenant(context.Background(), shop)
	order := createCashOrder(string(entity.OrderStatusOutForDelivery))
	order.ID = uuid.New().String()

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, id string) (*entity.Order, error) {
			assertTxCtx(t, callCtx, "deliver-tx")
			return order, nil
		},
	)
	disputeRepo.EXPECT().ExistsByOrderID(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, orderID uuid.UUID) (bool, error) {
			assertTxCtx(t, callCtx, "deliver-tx")
			return false, nil
		},
	)
	settings := &entity.ShopPaymentSettings{
		ShopID:                shop.ID,
		CashCommissionRate:    250,
		CashOnDeliveryEnabled: true,
	}
	shopRepo.EXPECT().GetPaymentSettings(gomock.Any(), shop.ID).DoAndReturn(
		func(callCtx context.Context, shopID uuid.UUID) (*entity.ShopPaymentSettings, error) {
			assertTxCtx(t, callCtx, "deliver-tx")
			return settings, nil
		},
	)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, p *entity.Payment) error {
			assertTxCtx(t, callCtx, "deliver-tx")
			return nil
		},
	)
	escrowRepo.EXPECT().FindByOrderID(gomock.Any(), order.ID).DoAndReturn(
		func(callCtx context.Context, orderID string) (*entity.EscrowAccount, error) {
			assertTxCtx(t, callCtx, "deliver-tx")
			return nil, sql.ErrNoRows
		},
	)
	orderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, o *entity.Order) error {
			assertTxCtx(t, callCtx, "deliver-tx")
			return nil
		},
	)
	notifService.EXPECT().NotifyOrderStatusChange(gomock.Any(), gomock.Any(), order.CustomerID, shop.ID).DoAndReturn(
		func(callCtx context.Context, o *entity.Order, customerID string, shopID uuid.UUID) error {
			assert.Nil(t, callCtx.Value(uowTxCtxKey{}), "NotifyOrderStatusChange must run post-commit with non-tx ctx")
			return nil
		},
	)

	res, err := uc.Execute(ctx, order.ID, &orderusecase.DeliverRequest{
		AmountReceived: 50000,
		Notes:          "Livré UoW",
	})

	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, 1, uow.called)
	assert.Equal(t, string(entity.OrderStatusDelivered), res.Status)
}

func TestSyncOrderPaymentUsecase_WithUnitOfWork_RepairMissingEscrow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	deliveryProofRepo := mockrepo.NewMockDeliveryProofRepository(ctrl)
	paymentRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	uow := &spyUoW{txVal: "sync-repair-tx"}

	uc := orderusecase.NewSyncOrderPaymentUsecase(
		orderRepo, paymentRepo, escrowRepo, deliveryProofRepo,
		paymentRegistry, nil, nil,
	).WithUnitOfWork(uow)

	shop := createSyncTestShop()
	order := createSyncTestOrder(shop.ID.String(), string(entity.OrderStatusConfirmed))
	orderUUID := uuid.MustParse(order.ID)
	payment := createSyncTestPayment(orderUUID, shop.ID, entity.PaymentStatusSuccess)
	ctx := tenant.WithTenant(context.Background(), shop)

	orderRepo.EXPECT().FindByID(gomock.Any(), order.ID).Return(order, nil)
	paymentRepo.EXPECT().FindBestPaymentForOrder(gomock.Any(), orderUUID).Return(payment, nil)
	escrowRepo.EXPECT().FindByOrderID(gomock.Any(), order.ID).Return(nil, sql.ErrNoRows)

	escrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, e *entity.EscrowAccount) error {
			assertTxCtx(t, callCtx, "sync-repair-tx")
			return nil
		},
	)
	deliveryProofRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(callCtx context.Context, p *entity.DeliveryProof) error {
			assertTxCtx(t, callCtx, "sync-repair-tx")
			return nil
		},
	)

	resp, err := uc.Execute(ctx, &orderusecase.SyncOrderPaymentRequest{OrderID: order.ID})

	assert.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, 1, uow.called)
	assert.True(t, resp.Synced)
	assert.Equal(t, string(entity.EscrowAccountFundsHeld), resp.EscrowStatus)
}

package installmentusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type uowTestCtxKey struct{}

type fakeInstallmentUoW struct {
	calls      int
	committed  bool
	rolledBack bool
	lastErr    error
}

func (f *fakeInstallmentUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, uowTestCtxKey{}, true)
	if err := fn(txCtx); err != nil {
		f.rolledBack = true
		f.lastErr = err
		return err
	}
	f.committed = true
	return nil
}

type uowPlanRepo struct {
	plan    *entity.InstallmentPlan
	err     error
	lastCtx context.Context
}

func (f *uowPlanRepo) Create(_ context.Context, _ *entity.InstallmentPlan) error {
	return nil
}

func (f *uowPlanRepo) Update(_ context.Context, _ *entity.InstallmentPlan) error {
	return nil
}

func (f *uowPlanRepo) GetByProductID(ctx context.Context, _ string) (*entity.InstallmentPlan, error) {
	f.lastCtx = ctx
	return f.plan, f.err
}

func (f *uowPlanRepo) ListByShopID(_ context.Context, _ string) ([]*entity.InstallmentPlan, error) {
	return nil, nil
}

func (f *uowPlanRepo) Delete(_ context.Context, _ string) error {
	return nil
}

type uowOrderInstallmentRepo struct {
	installments   []*entity.OrderInstallment
	createdBatch   []*entity.OrderInstallment
	createBatchErr error
	markedPaidID   string
	markedPaidRef  string
	lastCtx        context.Context
}

func (f *uowOrderInstallmentRepo) CreateBatch(ctx context.Context, installments []*entity.OrderInstallment) error {
	f.lastCtx = ctx
	if f.createBatchErr != nil {
		return f.createBatchErr
	}
	f.createdBatch = append(f.createdBatch, installments...)
	return nil
}

func (f *uowOrderInstallmentRepo) GetByOrderID(ctx context.Context, _ string) ([]*entity.OrderInstallment, error) {
	f.lastCtx = ctx
	return f.installments, nil
}

func (f *uowOrderInstallmentRepo) MarkAsPaid(ctx context.Context, id string, paymentRef string) error {
	f.lastCtx = ctx
	f.markedPaidID = id
	f.markedPaidRef = paymentRef
	return nil
}

func (f *uowOrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *uowOrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

func assertInTxCtx(t *testing.T, ctx context.Context, label string) {
	t.Helper()
	assert.Equal(t, true, ctx.Value(uowTestCtxKey{}), "txCtx doit être propagé à %s", label)
}

func TestCreateInstallmentOrder_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)

	zoneID := "zone-ouaga"
	planRepo := &uowPlanRepo{
		plan: &entity.InstallmentPlan{
			ID:                          uuid.New().String(),
			ProductID:                   "prod-1",
			NbTranches:                  2,
			DelaiJours:                  7,
			DeliveryZoneID:              &zoneID,
			InstallmentReleaseDelayDays: 5,
			IsActive:                    true,
		},
	}
	instRepo := &uowOrderInstallmentRepo{}

	uc := installmentusecase.NewCreateInstallmentOrderUsecase(
		nil, orderRepo, planRepo, nil, scoreRepo, instRepo,
	).WithUnitOfWork(uow)

	shopID := uuid.New().String()
	customerID := uuid.New().String()
	items := []*entity.OrderItem{{ProductID: "prod-1", PriceCents: 20000, Quantity: 1}}

	scoreRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).DoAndReturn(
		func(ctx context.Context, _ string) (*entity.CustomerReliabilityScore, error) {
			assertInTxCtx(t, ctx, "scoreRepo.FindByCustomerID")
			return nil, nil
		},
	)
	orderRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, o *entity.Order) (*entity.Order, error) {
			assertInTxCtx(t, ctx, "orderRepo.Create")
			return o, nil
		},
	)

	created, err := uc.Execute(context.Background(), shopID, customerID, 20000, items)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, 1, uow.calls)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
	assertInTxCtx(t, planRepo.lastCtx, "planRepo.GetByProductID")
	assertInTxCtx(t, instRepo.lastCtx, "installmentRepo.CreateBatch")
	assert.Len(t, instRepo.createdBatch, 2)
}

func TestCreateInstallmentOrder_WithUnitOfWork_RollbackOnCreateBatchError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)
	planRepo := &uowPlanRepo{
		plan: &entity.InstallmentPlan{
			ID:         uuid.New().String(),
			ProductID:  "prod-1",
			NbTranches: 2,
			DelaiJours: 7,
			IsActive:   true,
		},
	}
	instRepo := &uowOrderInstallmentRepo{
		createBatchErr: errors.New("db batch failure"),
	}

	uc := installmentusecase.NewCreateInstallmentOrderUsecase(
		nil, orderRepo, planRepo, nil, scoreRepo, instRepo,
	).WithUnitOfWork(uow)

	shopID := uuid.New().String()
	customerID := uuid.New().String()
	items := []*entity.OrderItem{{ProductID: "prod-1", PriceCents: 20000, Quantity: 1}}

	scoreRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).DoAndReturn(
		func(ctx context.Context, _ string) (*entity.CustomerReliabilityScore, error) {
			assertInTxCtx(t, ctx, "scoreRepo.FindByCustomerID")
			return nil, nil
		},
	)
	orderRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, o *entity.Order) (*entity.Order, error) {
			assertInTxCtx(t, ctx, "orderRepo.Create")
			return o, nil
		},
	)

	created, err := uc.Execute(context.Background(), shopID, customerID, 20000, items)
	assert.Nil(t, created)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "échec de la création des tranches")
	assert.Equal(t, 1, uow.calls)
	assert.False(t, uow.committed)
	assert.True(t, uow.rolledBack)
	assertInTxCtx(t, instRepo.lastCtx, "installmentRepo.CreateBatch")
}

func TestProcessInstallmentPayment_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 10000, time.Now().UTC().Add(24*time.Hour))
	tranche2 := entity.NewOrderInstallment(orderID, 2, 10000, time.Now().UTC().Add(48*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &uowOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{tranche1, tranche2},
	}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 10000,
		HeldCents:    0,
	}

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).DoAndReturn(
		func(ctx context.Context, _ string) (*entity.Order, error) {
			assertInTxCtx(t, ctx, "orderRepo.FindByID")
			return &entity.Order{
				ID:     orderID,
				ShopID: shopUUID.String(),
				Status: string(entity.OrderStatusPending),
			}, nil
		},
	)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
			assertInTxCtx(t, ctx, "walletRepo.FindByShopIDForUpdate")
			return wallet, nil
		},
	)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).DoAndReturn(
		func(ctx context.Context, _ *entity.MerchantWallet) error {
			assertInTxCtx(t, ctx, "walletRepo.Update")
			return nil
		},
	)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-UOW-1",
		AmountCents: 10000,
		ShopID:      shopUUID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, uow.calls)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
	assertInTxCtx(t, instRepo.lastCtx, "installmentRepo.MarkAsPaid")
	assert.Equal(t, tranche1.ID, instRepo.markedPaidID)
	assert.Equal(t, "PAY-UOW-1", instRepo.markedPaidRef)
	assert.Equal(t, int64(10000), wallet.HeldCents)
}

func TestReleaseEscrowFunds_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderID := uuid.New().String()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithTxnRepo(txnRepo).WithUnitOfWork(uow)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 10000,
		HeldCents:    10000,
	}

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).DoAndReturn(
		func(ctx context.Context, _ string) (*entity.Order, error) {
			assertInTxCtx(t, ctx, "orderRepo.FindByID")
			return &entity.Order{
				ID:         orderID,
				ShopID:     shopUUID.String(),
				TotalCents: 10000,
				Status:     string(entity.OrderStatusDelivered),
			}, nil
		},
	)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
			assertInTxCtx(t, ctx, "walletRepo.FindByShopIDForUpdate")
			return wallet, nil
		},
	)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).DoAndReturn(
		func(ctx context.Context, _ *entity.MerchantWallet) error {
			assertInTxCtx(t, ctx, "walletRepo.Update")
			return nil
		},
	)
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *entity.WalletTransaction) error {
			assertInTxCtx(t, ctx, "txnRepo.Create")
			return nil
		},
	)

	resp, err := uc.Execute(context.Background(), orderID)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, uow.calls)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
	assert.Equal(t, int64(500), resp.CommissionCents)
	assert.Equal(t, int64(9500), resp.NetMerchantCents)
	assert.Equal(t, int64(9500), resp.BalanceCents)
	assert.Equal(t, int64(9500), resp.AvailableCents)
}

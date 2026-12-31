package installmentusecase_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// ============================================================
// FAKES LÉGERS POUR LES INTERFACES SANS MOCK GÉNÉRÉ
// ============================================================

type fakeOrderInstallmentRepo struct {
	withTXCalled  bool
	installments  []*entity.OrderInstallment
	createdBatch  []*entity.OrderInstallment
	markAsPaidErr error
	markedPaidID  string
	markedPaidRef string
}

func (f *fakeOrderInstallmentRepo) WithTX(_ repository.Tx) repository.OrderInstallmentRepository {
	f.withTXCalled = true
	return f
}

func (f *fakeOrderInstallmentRepo) CreateBatch(_ context.Context, installments []*entity.OrderInstallment) error {
	f.createdBatch = append(f.createdBatch, installments...)
	return nil
}

func (f *fakeOrderInstallmentRepo) GetByOrderID(_ context.Context, _ string) ([]*entity.OrderInstallment, error) {
	return f.installments, nil
}

func (f *fakeOrderInstallmentRepo) MarkAsPaid(_ context.Context, id string, paymentRef string) error {
	if f.markAsPaidErr != nil {
		return f.markAsPaidErr
	}
	f.markedPaidID = id
	f.markedPaidRef = paymentRef
	return nil
}

func (f *fakeOrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *fakeOrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

type fakeInstallmentPlanRepo struct {
	plan *entity.InstallmentPlan
	err  error
}

func (f *fakeInstallmentPlanRepo) Create(_ context.Context, _ *entity.InstallmentPlan) error {
	return nil
}
func (f *fakeInstallmentPlanRepo) Update(_ context.Context, _ *entity.InstallmentPlan) error {
	return nil
}
func (f *fakeInstallmentPlanRepo) GetByProductID(_ context.Context, _ string) (*entity.InstallmentPlan, error) {
	return f.plan, f.err
}
func (f *fakeInstallmentPlanRepo) ListByShopID(_ context.Context, _ string) ([]*entity.InstallmentPlan, error) {
	return nil, nil
}
func (f *fakeInstallmentPlanRepo) Delete(_ context.Context, _ string) error {
	return nil
}

// ============================================================
// TESTS : CreateInstallmentOrderUsecase (PR #219)
// ============================================================

func TestCreateInstallmentOrder_ValidationErrors(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	txManager := mockrepo.NewMockTxManager(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)
	planRepo := &fakeInstallmentPlanRepo{}
	instRepo := &fakeOrderInstallmentRepo{}

	uc := installmentusecase.NewCreateInstallmentOrderUsecase(
		txManager, orderRepo, planRepo, nil, scoreRepo, instRepo,
	)

	validShopID := uuid.New().String()
	validItems := []*entity.OrderItem{{ProductID: "prod-1", PriceCents: 10000, Quantity: 1}}

	t.Run("invalid shop_id", func(t *testing.T) {
		order, err := uc.Execute(context.Background(), "not-a-uuid", "cust-1", 10000, validItems)
		assert.Nil(t, order)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "identifiant boutique invalide")
	})

	t.Run("non-positive total", func(t *testing.T) {
		order, err := uc.Execute(context.Background(), validShopID, "cust-1", 0, validItems)
		assert.Nil(t, order)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "montant commande invalide")
	})

	t.Run("empty items", func(t *testing.T) {
		order, err := uc.Execute(context.Background(), validShopID, "cust-1", 10000, nil)
		assert.Nil(t, order)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "au moins un article est requis")
	})
}

func TestCreateInstallmentOrder_PersistsPlanDelayAndPropagatesTx(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)

	zoneID := "zone-ouaga"
	planRepo := &fakeInstallmentPlanRepo{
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
	instRepo := &fakeOrderInstallmentRepo{}

	uc := installmentusecase.NewCreateInstallmentOrderUsecase(
		txManager, orderRepo, planRepo, nil, scoreRepo, instRepo,
	)

	shopID := uuid.New().String()
	customerID := uuid.New().String()
	items := []*entity.OrderItem{{ProductID: "prod-1", PriceCents: 20000, Quantity: 1}}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	orderRepo.EXPECT().WithTX(mockTx).Return(orderRepo)
	scoreRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).Return(nil, nil)
	orderRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *entity.Order) (*entity.Order, error) {
			require.NotNil(t, o.DeliveryZoneID)
			assert.Equal(t, zoneID, *o.DeliveryZoneID)
			assert.Equal(t, 5, o.InstallmentReleaseDelayDays)
			return o, nil
		},
	)
	mockTx.EXPECT().Commit().Return(nil)
	mockTx.EXPECT().Rollback().Return(sql.ErrTxDone)

	created, err := uc.Execute(context.Background(), shopID, customerID, 20000, items)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.True(t, instRepo.withTXCalled, "WithTX doit être propagé au repository des tranches")
	assert.Len(t, instRepo.createdBatch, 2)
}

// ============================================================
// TESTS : ProcessInstallmentPaymentUsecase (PR #218)
// ============================================================

func TestProcessInstallmentPayment_RejectsShopMismatchAndInvalidStatus(t *testing.T) {
	shopID := uuid.New().String()
	otherShopID := uuid.New().String()
	orderID := uuid.New().String()

	cases := []struct {
		name        string
		order       *entity.Order
		errContains string
	}{
		{
			name:        "shop_id mismatch",
			order:       &entity.Order{ID: orderID, ShopID: otherShopID, Status: string(entity.OrderStatusPending)},
			errContains: "shop_id mismatch",
		},
		{
			name:        "cancelled order",
			order:       &entity.Order{ID: orderID, ShopID: shopID, Status: string(entity.OrderStatusCancelled)},
			errContains: "impossible de payer une tranche",
		},
		{
			name:        "rejected order",
			order:       &entity.Order{ID: orderID, ShopID: shopID, Status: string(entity.OrderStatusRejected)},
			errContains: "impossible de payer une tranche",
		},
		{
			name:        "expired order",
			order:       &entity.Order{ID: orderID, ShopID: shopID, Status: string(entity.OrderStatusExpired)},
			errContains: "impossible de payer une tranche",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			txManager := mockrepo.NewMockTxManager(ctrl)
			mockTx := mockrepo.NewMockTx(ctrl)
			orderRepo := mockrepo.NewMockOrderRepository(ctrl)
			walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
			instRepo := &fakeOrderInstallmentRepo{}

			uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
				txManager, instRepo, walletRepo, orderRepo, nil,
			)

			txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
			walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo)
			orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(tc.order, nil)
			mockTx.EXPECT().Rollback().Return(nil)

			err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
				OrderID:     orderID,
				TrancheNum:  1,
				PaymentRef:  "PAY-1",
				AmountCents: 10000,
				ShopID:      shopID,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errContains)
			assert.Empty(t, instRepo.markedPaidID)
		})
	}
}

func TestProcessInstallmentPayment_PropagatesTxAndHoldsFunds(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 10000, time.Now().UTC().Add(24*time.Hour))
	tranche2 := entity.NewOrderInstallment(orderID, 2, 10000, time.Now().UTC().Add(48*time.Hour))

	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &fakeOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{tranche1, tranche2},
	}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager, instRepo, walletRepo, orderRepo, nil,
	)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 10000,
		HeldCents:    0,
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:     orderID,
		ShopID: shopUUID.String(),
		Status: string(entity.OrderStatusPending),
	}, nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)
	mockTx.EXPECT().Commit().Return(nil)
	mockTx.EXPECT().Rollback().Return(sql.ErrTxDone)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-REF-1",
		AmountCents: 10000,
		ShopID:      shopUUID.String(),
	})
	require.NoError(t, err)
	assert.True(t, instRepo.withTXCalled, "WithTX doit être propagé au repository des tranches")
	assert.Equal(t, tranche1.ID, instRepo.markedPaidID)
	assert.Equal(t, "PAY-REF-1", instRepo.markedPaidRef)
	assert.Equal(t, int64(10000), wallet.HeldCents)
}

// ============================================================
// TESTS : ReleaseEscrowFundsUsecase (PR #218)
// ============================================================

func TestReleaseEscrowFunds_RejectsInvalidOrderStatus(t *testing.T) {
	shopID := uuid.New().String()
	orderID := uuid.New().String()

	statuses := []entity.OrderStatus{
		entity.OrderStatusCancelled,
		entity.OrderStatusRejected,
		entity.OrderStatusExpired,
		entity.OrderStatusDisputed,
	}

	for _, st := range statuses {
		t.Run(string(st), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			txManager := mockrepo.NewMockTxManager(ctrl)
			mockTx := mockrepo.NewMockTx(ctrl)
			orderRepo := mockrepo.NewMockOrderRepository(ctrl)
			walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)

			uc := installmentusecase.NewReleaseEscrowFundsUsecase(
				txManager, orderRepo, walletRepo, nil,
			)

			txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
			orderRepo.EXPECT().WithTX(mockTx).Return(orderRepo).AnyTimes()
			orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
				ID:         orderID,
				ShopID:     shopID,
				TotalCents: 10000,
				Status:     string(st),
			}, nil)
			mockTx.EXPECT().Rollback().Return(nil)

			resp, err := uc.Execute(context.Background(), orderID)
			assert.Nil(t, resp)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "impossible de libérer les fonds")
		})
	}
}

func TestReleaseEscrowFunds_FailClosedOnDuplicateLedgerKey(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()

	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager, orderRepo, walletRepo, nil,
	).WithTxnRepo(txnRepo)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 10000,
		HeldCents:    10000,
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	orderRepo.EXPECT().WithTX(mockTx).Return(orderRepo).AnyTimes()
	walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo)
	txnRepo.EXPECT().WithTX(mockTx).Return(txnRepo)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     shopUUID.String(),
		TotalCents: 10000,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(
		errors.New("pq: duplicate key value violates unique constraint (23505)"),
	)
	// Fail-closed : Commit ne doit PAS être appelé, Rollback DOIT être appelé
	mockTx.EXPECT().Rollback().Return(nil)

	resp, err := uc.Execute(context.Background(), orderID)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create commission_debit transaction")
}

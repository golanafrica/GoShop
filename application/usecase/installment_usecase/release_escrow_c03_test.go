package installmentusecase_test

import (
	"context"
	"testing"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type c03OrderInstallmentRepo struct {
	installments []*entity.OrderInstallment
	err          error
	lastCtx      context.Context
}

func (f *c03OrderInstallmentRepo) CreateBatch(_ context.Context, _ []*entity.OrderInstallment) error {
	return nil
}

func (f *c03OrderInstallmentRepo) GetByOrderID(ctx context.Context, _ string) ([]*entity.OrderInstallment, error) {
	f.lastCtx = ctx
	return f.installments, f.err
}

func (f *c03OrderInstallmentRepo) MarkAsPaid(_ context.Context, _ string, _ string) error {
	return nil
}

func (f *c03OrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *c03OrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

type c03EscrowReservationRepo struct {
	claimErr        error
	claimCalls      int
	lastCtx         context.Context
	lastOrderID     uuid.UUID
	lastShopID      uuid.UUID
	lastAmountCents int64
}

func (f *c03EscrowReservationRepo) RecordHold(_ context.Context, _, _ uuid.UUID, _ int64) error {
	return nil
}

func (f *c03EscrowReservationRepo) ClaimRelease(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error {
	f.lastCtx = ctx
	f.claimCalls++
	f.lastOrderID = orderID
	f.lastShopID = shopID
	f.lastAmountCents = amountCents
	return f.claimErr
}

func TestReleaseEscrowFunds_C03_RejectsNonDeliveredStatuses(t *testing.T) {
	statuses := []entity.OrderStatus{
		entity.OrderStatusPending,
		entity.OrderStatusConfirmed,
		entity.OrderStatusOutForDelivery,
	}

	for _, status := range statuses {
		t.Run(string(status), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			uow := &fakeInstallmentUoW{}
			shopUUID := uuid.New()
			orderUUID := uuid.New()
			orderID := orderUUID.String()

			orderRepo := mockrepo.NewMockOrderRepository(ctrl)
			walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
			instRepo := &c03OrderInstallmentRepo{}
			escrowRepo := &c03EscrowReservationRepo{}

			uc := installmentusecase.NewReleaseEscrowFundsUsecase(
				nil, orderRepo, walletRepo, nil,
			).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

			orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
				ID:         orderID,
				ShopID:     shopUUID.String(),
				TotalCents: 10000,
				Status:     string(status),
			}, nil)

			resp, err := uc.Execute(context.Background(), orderID)
			assert.Nil(t, resp)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "statut requis")
			assert.Equal(t, 0, escrowRepo.claimCalls)
			assert.True(t, uow.rolledBack)
		})
	}
}

func TestReleaseEscrowFunds_C03_RejectsCrossTenantOrder(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	ownerShopUUID := uuid.New()
	otherShopUUID := uuid.New()
	orderID := uuid.New().String()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &c03OrderInstallmentRepo{}
	escrowRepo := &c03EscrowReservationRepo{}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     ownerShopUUID.String(),
		TotalCents: 10000,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: otherShopUUID})
	resp, err := uc.Execute(ctx, orderID)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n'appartient pas au marchand courant")
	assert.Equal(t, 0, escrowRepo.claimCalls)
	assert.True(t, uow.rolledBack)
}

func TestReleaseEscrowFunds_C03_RejectsNoInstallments(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderID := uuid.New().String()

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &c03OrderInstallmentRepo{installments: []*entity.OrderInstallment{}}
	escrowRepo := &c03EscrowReservationRepo{}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     shopUUID.String(),
		TotalCents: 10000,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)

	resp, err := uc.Execute(context.Background(), orderID)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aucune tranche trouvée")
	assert.Equal(t, 0, escrowRepo.claimCalls)
	assert.True(t, uow.rolledBack)
}

func TestReleaseEscrowFunds_C03_RejectsUnpaidOrUnderpaidInstallments(t *testing.T) {
	t.Run("unpaid installment", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		uow := &fakeInstallmentUoW{}
		shopUUID := uuid.New()
		orderID := uuid.New().String()

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &c03OrderInstallmentRepo{
			installments: []*entity.OrderInstallment{
				{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 5000, Status: entity.InstallmentPaid},
				{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 5000, Status: entity.InstallmentPending},
			},
		}
		escrowRepo := &c03EscrowReservationRepo{}

		uc := installmentusecase.NewReleaseEscrowFundsUsecase(
			nil, orderRepo, walletRepo, nil,
		).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

		orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
			ID:         orderID,
			ShopID:     shopUUID.String(),
			TotalCents: 10000,
			Status:     string(entity.OrderStatusDelivered),
		}, nil)

		resp, err := uc.Execute(context.Background(), orderID)
		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "n'est pas payée")
		assert.Equal(t, 0, escrowRepo.claimCalls)
		assert.True(t, uow.rolledBack)
	})

	t.Run("paid sum less than total", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		uow := &fakeInstallmentUoW{}
		shopUUID := uuid.New()
		orderID := uuid.New().String()

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &c03OrderInstallmentRepo{
			installments: []*entity.OrderInstallment{
				{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 4000, Status: entity.InstallmentPaid},
				{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 4000, Status: entity.InstallmentPaid},
			},
		}
		escrowRepo := &c03EscrowReservationRepo{}

		uc := installmentusecase.NewReleaseEscrowFundsUsecase(
			nil, orderRepo, walletRepo, nil,
		).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

		orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
			ID:         orderID,
			ShopID:     shopUUID.String(),
			TotalCents: 10000,
			Status:     string(entity.OrderStatusDelivered),
		}, nil)

		resp, err := uc.Execute(context.Background(), orderID)
		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "montant payé des tranches insuffisant")
		assert.Equal(t, 0, escrowRepo.claimCalls)
		assert.True(t, uow.rolledBack)
	})
}

func TestReleaseEscrowFunds_C03_RejectsAlreadyReleasedAndInsufficientHeld(t *testing.T) {
	cases := []struct {
		name     string
		claimErr error
	}{
		{name: "already released", claimErr: repository.ErrInstallmentEscrowAlreadyReleased},
		{name: "insufficient held", claimErr: repository.ErrInstallmentEscrowInsufficientHeld},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			uow := &fakeInstallmentUoW{}
			shopUUID := uuid.New()
			orderUUID := uuid.New()
			orderID := orderUUID.String()

			orderRepo := mockrepo.NewMockOrderRepository(ctrl)
			walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
			instRepo := &c03OrderInstallmentRepo{
				installments: []*entity.OrderInstallment{
					{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 5000, Status: entity.InstallmentPaid},
					{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 5000, Status: entity.InstallmentPaid},
				},
			}
			escrowRepo := &c03EscrowReservationRepo{claimErr: tc.claimErr}

			uc := installmentusecase.NewReleaseEscrowFundsUsecase(
				nil, orderRepo, walletRepo, nil,
			).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

			orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
				ID:         orderID,
				ShopID:     shopUUID.String(),
				TotalCents: 10000,
				Status:     string(entity.OrderStatusDelivered),
			}, nil)

			resp, err := uc.Execute(context.Background(), orderID)
			assert.Nil(t, resp)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.claimErr)
			assert.Equal(t, 1, escrowRepo.claimCalls)
			assert.Equal(t, orderUUID, escrowRepo.lastOrderID)
			assert.Equal(t, shopUUID, escrowRepo.lastShopID)
			assert.Equal(t, int64(10000), escrowRepo.lastAmountCents)
			assert.True(t, uow.rolledBack)
		})
	}
}

func TestReleaseEscrowFunds_C03_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	orderID := orderUUID.String()
	totalCents := int64(10000)

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	instRepo := &c03OrderInstallmentRepo{
		installments: []*entity.OrderInstallment{
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 6000, Status: entity.InstallmentPaid},
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 4000, Status: entity.InstallmentPaid},
		},
	}
	escrowRepo := &c03EscrowReservationRepo{}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithTxnRepo(txnRepo).WithUnitOfWork(uow).WithInstallmentRepo(instRepo).WithEscrowReservationRepo(escrowRepo)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: totalCents,
		HeldCents:    totalCents,
	}

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).DoAndReturn(
		func(ctx context.Context, _ string) (*entity.Order, error) {
			assertInTxCtx(t, ctx, "orderRepo.FindByID")
			return &entity.Order{
				ID:         orderID,
				ShopID:     shopUUID.String(),
				TotalCents: totalCents,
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

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, uow.calls)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
	assertInTxCtx(t, instRepo.lastCtx, "installmentRepo.GetByOrderID")
	assertInTxCtx(t, escrowRepo.lastCtx, "escrowReservationRepo.ClaimRelease")
	assert.Equal(t, 1, escrowRepo.claimCalls)
	assert.Equal(t, orderUUID, escrowRepo.lastOrderID)
	assert.Equal(t, shopUUID, escrowRepo.lastShopID)
	assert.Equal(t, totalCents, escrowRepo.lastAmountCents)
	assert.Equal(t, int64(500), resp.CommissionCents)
	assert.Equal(t, int64(9500), resp.NetMerchantCents)
	assert.Equal(t, int64(9500), resp.BalanceCents)
	assert.Equal(t, int64(9500), resp.AvailableCents)
}

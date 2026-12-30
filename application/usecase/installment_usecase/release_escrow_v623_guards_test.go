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

type releaseGuardOrderInstallmentRepo struct {
	installments []*entity.OrderInstallment
	err          error
}

func (f *releaseGuardOrderInstallmentRepo) CreateBatch(_ context.Context, _ []*entity.OrderInstallment) error {
	return nil
}

func (f *releaseGuardOrderInstallmentRepo) GetByOrderID(_ context.Context, _ string) ([]*entity.OrderInstallment, error) {
	return f.installments, f.err
}

func (f *releaseGuardOrderInstallmentRepo) MarkAsPaid(_ context.Context, _ string, _ string) error {
	return nil
}

func (f *releaseGuardOrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *releaseGuardOrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

type releaseGuardEscrowReservationRepo struct {
	claimErr        error
	claimCalls      int
	lastOrderID     uuid.UUID
	lastShopID      uuid.UUID
	lastAmountCents int64
}

func (f *releaseGuardEscrowReservationRepo) RecordHold(_ context.Context, _, _ uuid.UUID, _ int64) error {
	return nil
}

func (f *releaseGuardEscrowReservationRepo) ClaimRelease(_ context.Context, orderID, shopID uuid.UUID, amountCents int64) error {
	f.claimCalls++
	f.lastOrderID = orderID
	f.lastShopID = shopID
	f.lastAmountCents = amountCents
	return f.claimErr
}

type releaseGuardDisputeRepo struct {
	repository.DisputeRepository
	exists bool
	err    error
	calls  int
}

func (f *releaseGuardDisputeRepo) ExistsByOrderID(_ context.Context, _ uuid.UUID) (bool, error) {
	f.calls++
	return f.exists, f.err
}

func (f *releaseGuardDisputeRepo) WithTX(_ repository.Tx) repository.DisputeRepository {
	return f
}

type releaseGuardRefundGuard struct {
	blocked bool
	err     error
	calls   int
}

func (f *releaseGuardRefundGuard) HasBlockingRefundForOrder(_ context.Context, _ uuid.UUID) (bool, error) {
	f.calls++
	return f.blocked, f.err
}

func TestReleaseEscrowFunds_BlockedByActiveDispute(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	orderID := orderUUID.String()
	totalCents := int64(10000)

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &releaseGuardOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 5000, Status: entity.InstallmentPaid},
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 5000, Status: entity.InstallmentPaid},
		},
	}
	escrowRepo := &releaseGuardEscrowReservationRepo{}
	disputeRepo := &releaseGuardDisputeRepo{exists: true}
	refundGuard := &releaseGuardRefundGuard{blocked: false}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithUnitOfWork(uow).
		WithInstallmentRepo(instRepo).
		WithEscrowReservationRepo(escrowRepo).
		WithDisputeRepo(disputeRepo).
		WithRefundGuard(refundGuard)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     shopUUID.String(),
		TotalCents: totalCents,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentReleaseBlockedByDispute)
	assert.Equal(t, 1, disputeRepo.calls)
	assert.Equal(t, 0, escrowRepo.claimCalls)
	assert.True(t, uow.rolledBack)
}

func TestReleaseEscrowFunds_BlockedByActiveRefund(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	orderID := orderUUID.String()
	totalCents := int64(10000)

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &releaseGuardOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 5000, Status: entity.InstallmentPaid},
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 5000, Status: entity.InstallmentPaid},
		},
	}
	escrowRepo := &releaseGuardEscrowReservationRepo{}
	disputeRepo := &releaseGuardDisputeRepo{exists: false}
	refundGuard := &releaseGuardRefundGuard{blocked: true}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithUnitOfWork(uow).
		WithInstallmentRepo(instRepo).
		WithEscrowReservationRepo(escrowRepo).
		WithDisputeRepo(disputeRepo).
		WithRefundGuard(refundGuard)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     shopUUID.String(),
		TotalCents: totalCents,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentReleaseBlockedByRefund)
	assert.Equal(t, 1, disputeRepo.calls)
	assert.Equal(t, 1, refundGuard.calls)
	assert.Equal(t, 0, escrowRepo.claimCalls)
	assert.True(t, uow.rolledBack)
}

func TestReleaseEscrowFunds_SucceedsWhenNoDisputeAndNoRefund(t *testing.T) {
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
	instRepo := &releaseGuardOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 6000, Status: entity.InstallmentPaid},
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 2, AmountCents: 4000, Status: entity.InstallmentPaid},
		},
	}
	escrowRepo := &releaseGuardEscrowReservationRepo{}
	disputeRepo := &releaseGuardDisputeRepo{exists: false}
	refundGuard := &releaseGuardRefundGuard{blocked: false}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithTxnRepo(txnRepo).
		WithUnitOfWork(uow).
		WithInstallmentRepo(instRepo).
		WithEscrowReservationRepo(escrowRepo).
		WithDisputeRepo(disputeRepo).
		WithRefundGuard(refundGuard)

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: totalCents,
		HeldCents:    totalCents,
	}

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(&entity.Order{
		ID:         orderID,
		ShopID:     shopUUID.String(),
		TotalCents: totalCents,
		Status:     string(entity.OrderStatusDelivered),
	}, nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, disputeRepo.calls)
	assert.Equal(t, 1, refundGuard.calls)
	assert.Equal(t, 1, escrowRepo.claimCalls)
	assert.Equal(t, orderUUID, escrowRepo.lastOrderID)
	assert.Equal(t, shopUUID, escrowRepo.lastShopID)
	assert.Equal(t, totalCents, escrowRepo.lastAmountCents)
	assert.Equal(t, int64(500), resp.CommissionCents)
	assert.Equal(t, int64(9500), resp.NetMerchantCents)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
}

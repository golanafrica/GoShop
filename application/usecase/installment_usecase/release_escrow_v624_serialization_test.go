package installmentusecase_test

import (
	"context"
	"testing"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type v624FakeTx struct {
	repository.Tx
	committed  bool
	rolledBack bool
}

func (f *v624FakeTx) Commit() error {
	f.committed = true
	return nil
}

func (f *v624FakeTx) Rollback() error {
	f.rolledBack = true
	return nil
}

type v624FakeTxManager struct {
	tx    *v624FakeTx
	calls int
}

func (f *v624FakeTxManager) BeginTx(_ context.Context) (repository.Tx, error) {
	f.calls++
	return f.tx, nil
}

type v624LockingOrderRepo struct {
	repository.OrderRepository
	order         *entity.Order
	findCalls     int
	lockCalls     int
	withTXCalls   int
	lastTx        repository.Tx
}

func (r *v624LockingOrderRepo) WithTX(tx repository.Tx) repository.OrderRepository {
	r.withTXCalls++
	r.lastTx = tx
	return r
}

func (r *v624LockingOrderRepo) FindByID(_ context.Context, _ string) (*entity.Order, error) {
	r.findCalls++
	return r.order, nil
}

func (r *v624LockingOrderRepo) FindByIDForUpdate(_ context.Context, _ string) (*entity.Order, error) {
	r.lockCalls++
	return r.order, nil
}

type v624InstallmentRepoWithTX struct {
	*releaseGuardOrderInstallmentRepo
	withTXCalls int
	lastTx      repository.Tx
}

func (r *v624InstallmentRepoWithTX) WithTX(tx repository.Tx) repository.OrderInstallmentRepository {
	r.withTXCalls++
	r.lastTx = tx
	return r
}

type v624RefundGuardWithTX struct {
	*releaseGuardRefundGuard
	withTXCalls int
	lastTx      repository.Tx
}

func (r *v624RefundGuardWithTX) WithTX(tx repository.Tx) repository.InstallmentRefundGuard {
	r.withTXCalls++
	r.lastTx = tx
	return r
}

type v624WalletRepoStub struct {
	repository.MerchantWalletRepository
	wallet      *entity.MerchantWallet
	withTXCalls int
	updateCalls int
}

func (r *v624WalletRepoStub) WithTX(_ repository.Tx) repository.MerchantWalletRepository {
	r.withTXCalls++
	return r
}

func (r *v624WalletRepoStub) FindByShopIDForUpdate(_ context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
	return r.wallet, nil
}

func (r *v624WalletRepoStub) Update(_ context.Context, w *entity.MerchantWallet) error {
	r.updateCalls++
	r.wallet = w
	return nil
}

func TestReleaseEscrowFunds_V624_UoWUsesFindByIDForUpdate(t *testing.T) {
	uow := &fakeInstallmentUoW{}
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	orderID := orderUUID.String()
	totalCents := int64(10000)

	orderRepo := &v624LockingOrderRepo{
		order: &entity.Order{
			ID:         orderID,
			ShopID:     shopUUID.String(),
			TotalCents: totalCents,
			Status:     string(entity.OrderStatusDelivered),
		},
	}
	walletRepo := &v624WalletRepoStub{
		wallet: &entity.MerchantWallet{
			ShopID:       shopUUID,
			BalanceCents: totalCents,
			HeldCents:    totalCents,
		},
	}
	instRepo := &releaseGuardOrderInstallmentRepo{
		installments: []*entity.OrderInstallment{
			{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 10000, Status: entity.InstallmentPaid},
		},
	}
	escrowRepo := &releaseGuardEscrowReservationRepo{}
	disputeRepo := &releaseGuardDisputeRepo{exists: false}
	refundGuard := &releaseGuardRefundGuard{blocked: false}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		nil, orderRepo, walletRepo, nil,
	).WithUnitOfWork(uow).
		WithInstallmentRepo(instRepo).
		WithEscrowReservationRepo(escrowRepo).
		WithDisputeRepo(disputeRepo).
		WithRefundGuard(refundGuard)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, orderRepo.lockCalls, "expected FindByIDForUpdate to be called once on uow path")
	assert.Equal(t, 0, orderRepo.findCalls, "expected FindByID not to be called when OrderLockingReader is implemented")
	assert.Equal(t, 0, orderRepo.withTXCalls)
	assert.True(t, uow.committed)
	assert.False(t, uow.rolledBack)
}

func TestReleaseEscrowFunds_V624_BeginTxPropagatesWithTXAndLocksOrder(t *testing.T) {
	tx := &v624FakeTx{}
	txManager := &v624FakeTxManager{tx: tx}
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	orderID := orderUUID.String()
	totalCents := int64(10000)

	orderRepo := &v624LockingOrderRepo{
		order: &entity.Order{
			ID:         orderID,
			ShopID:     shopUUID.String(),
			TotalCents: totalCents,
			Status:     string(entity.OrderStatusDelivered),
		},
	}
	walletRepo := &v624WalletRepoStub{
		wallet: &entity.MerchantWallet{
			ShopID:       shopUUID,
			BalanceCents: totalCents,
			HeldCents:    totalCents,
		},
	}
	instRepo := &v624InstallmentRepoWithTX{
		releaseGuardOrderInstallmentRepo: &releaseGuardOrderInstallmentRepo{
			installments: []*entity.OrderInstallment{
				{ID: uuid.New().String(), OrderID: orderID, TrancheNumber: 1, AmountCents: 10000, Status: entity.InstallmentPaid},
			},
		},
	}
	escrowRepo := &releaseGuardEscrowReservationRepo{}
	disputeRepo := &releaseGuardDisputeRepo{exists: false}
	refundGuard := &v624RefundGuardWithTX{
		releaseGuardRefundGuard: &releaseGuardRefundGuard{blocked: false},
	}

	uc := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager, orderRepo, walletRepo, nil,
	).WithInstallmentRepo(instRepo).
		WithEscrowReservationRepo(escrowRepo).
		WithDisputeRepo(disputeRepo).
		WithRefundGuard(refundGuard)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopUUID})
	resp, err := uc.Execute(ctx, orderID)
	require.NoError(t, err)
	require.NotNil(t, resp)

	assert.Equal(t, 1, txManager.calls)
	assert.Equal(t, 1, orderRepo.withTXCalls)
	assert.Same(t, tx, orderRepo.lastTx)
	assert.Equal(t, 1, orderRepo.lockCalls)
	assert.Equal(t, 0, orderRepo.findCalls)

	assert.Equal(t, 1, instRepo.withTXCalls)
	assert.Same(t, tx, instRepo.lastTx)

	assert.Equal(t, 1, refundGuard.withTXCalls)
	assert.Same(t, tx, refundGuard.lastTx)

	assert.Equal(t, 1, walletRepo.withTXCalls)
	assert.Equal(t, 1, walletRepo.updateCalls)
	assert.True(t, tx.committed)
}

package withdrawalusecase_test

import (
	"context"
	"errors"
	"testing"

	withdrawalusecase "Goshop/application/usecase/withdrawal_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type payoutTxCtxKey struct{}

type fakePayoutUnitOfWork struct {
	txVal      string
	calls      int
	rolledBack bool
}

func (f *fakePayoutUnitOfWork) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, payoutTxCtxKey{}, f.txVal)
	err := fn(txCtx)
	if err != nil {
		f.rolledBack = true
	}
	return err
}

func TestProcessPayoutWebhookUsecase_WithUnitOfWork_PayoutSuccess_PropagatesTxCtx(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	withdrawalRepo := mockrepo.NewMockWithdrawalRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakePayoutUnitOfWork{txVal: "tx-payout-success"}

	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(
		withdrawalRepo, walletRepo, txnRepo, nil,
	).WithUnitOfWork(uow)

	ctx := context.Background()
	withdrawalID := uuid.New()
	shopID := uuid.New()
	provRef := "prov-uow-success-1"

	withdrawal := &entity.Withdrawal{
		ID:             withdrawalID,
		ShopID:         shopID,
		ProviderRef:    &provRef,
		AmountCents:    10000,
		FeesCents:      500,
		NetAmountCents: 9500,
		Status:         entity.WithdrawalStatusPending,
	}

	withdrawalRepo.EXPECT().FindByProviderRef(ctx, provRef).Return(withdrawal, nil)
	withdrawalRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), provRef).
		DoAndReturn(func(gotCtx context.Context, ref string) (*entity.Withdrawal, error) {
			assert.Equal(t, "tx-payout-success", gotCtx.Value(payoutTxCtxKey{}))
			assert.Equal(t, provRef, ref)
			return withdrawal, nil
		})
	withdrawalRepo.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, w *entity.Withdrawal) error {
			assert.Equal(t, "tx-payout-success", gotCtx.Value(payoutTxCtxKey{}))
			assert.Equal(t, entity.WithdrawalStatusSuccess, w.Status)
			return nil
		})

	err := uc.Execute(ctx, provRef, "payout.success", map[string]interface{}{
		"operatorTransId": "OP-12345",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, uow.calls)
	assert.False(t, uow.rolledBack)
}

func TestProcessPayoutWebhookUsecase_WithUnitOfWork_PayoutFailed_23505Rollback(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	withdrawalRepo := mockrepo.NewMockWithdrawalRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakePayoutUnitOfWork{txVal: "tx-payout-failed"}

	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(
		withdrawalRepo, walletRepo, txnRepo, nil,
	).WithUnitOfWork(uow)

	ctx := context.Background()
	withdrawalID := uuid.New()
	shopID := uuid.New()
	provRef := "prov-uow-failed-1"

	withdrawal := &entity.Withdrawal{
		ID:          withdrawalID,
		ShopID:      shopID,
		ProviderRef: &provRef,
		AmountCents: 10000,
		Status:      entity.WithdrawalStatusPending,
	}

	wallet := entity.NewMerchantWallet(shopID)
	wallet.BalanceCents = 50000

	withdrawalRepo.EXPECT().FindByProviderRef(ctx, provRef).Return(withdrawal, nil)
	withdrawalRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), provRef).
		DoAndReturn(func(gotCtx context.Context, ref string) (*entity.Withdrawal, error) {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return withdrawal, nil
		})
	txnRepo.EXPECT().FindByReferenceID(gomock.Any(), "withdrawal_reversal", withdrawalID.String()).
		DoAndReturn(func(gotCtx context.Context, refType, refID string) (*entity.WalletTransaction, error) {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return nil, repository.ErrWalletTransactionNotFound
		})
	withdrawalRepo.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, w *entity.Withdrawal) error {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return nil
		})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopID).
		DoAndReturn(func(gotCtx context.Context, id uuid.UUID) (*entity.MerchantWallet, error) {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return wallet, nil
		})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, w *entity.MerchantWallet) error {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return nil
		})
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, txn *entity.WalletTransaction) error {
			assert.Equal(t, "tx-payout-failed", gotCtx.Value(payoutTxCtxKey{}))
			return errors.New("duplicate key value violates unique constraint (SQLSTATE 23505)")
		})

	err := uc.Execute(ctx, provRef, "payout.failed", map[string]interface{}{
		"errorMessage": "provider failure",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "concurrent payout reverse unique violation")
	assert.Equal(t, 1, uow.calls)
	assert.True(t, uow.rolledBack)
}

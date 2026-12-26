package walletusecase_test

import (
	"context"
	"database/sql"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type walletUowCtxKey struct{}

type fakeWalletUnitOfWork struct {
	calls      int
	committed  int
	rolledBack int
}

func (f *fakeWalletUnitOfWork) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, walletUowCtxKey{}, f.calls)
	if err := fn(txCtx); err != nil {
		f.rolledBack++
		return err
	}
	f.committed++
	return nil
}

func assertHasWalletTxCtx(t *testing.T, ctx context.Context) {
	t.Helper()
	assert.NotNil(t, ctx.Value(walletUowCtxKey{}), "expected repository call to receive txCtx from UnitOfWork.WithinTx")
}

func TestCreditWalletUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	uow := &fakeWalletUnitOfWork{}

	uc := walletusecase.NewCreditWalletUsecase(walletRepo, txnRepo, escrowRepo, nil).WithUnitOfWork(uow)
	ctx, shopID := createWalletTestContext()
	shopUUID := uuid.MustParse(shopID)
	wallet := entity.NewMerchantWallet(shopUUID)
	wallet.BalanceCents = 50000

	refType := "order"
	refID := "order-uow-1"

	escrowRepo.EXPECT().FindByOrderID(gomock.Any(), refID).DoAndReturn(func(txCtx context.Context, _ string) (*entity.EscrowAccount, error) {
		assertHasWalletTxCtx(t, txCtx)
		return nil, sql.ErrNoRows
	})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasWalletTxCtx(t, txCtx)
		return wallet, nil
	})
	txnRepo.EXPECT().FindByReferenceID(gomock.Any(), refType, refID).DoAndReturn(func(txCtx context.Context, _, _ string) (*entity.WalletTransaction, error) {
		assertHasWalletTxCtx(t, txCtx)
		return nil, sql.ErrNoRows
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.WalletTransaction) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})

	resp, err := uc.CreditFromSale(ctx, shopID, 10000, refID)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, entity.WalletTxSaleCredit, resp.TransactionType)
	assert.Equal(t, int64(10000), resp.AmountCents)
	assert.Equal(t, int64(60000), resp.BalanceAfterCents)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestDebitWalletUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakeWalletUnitOfWork{}

	uc := walletusecase.NewDebitWalletUsecase(walletRepo, txnRepo, nil).WithUnitOfWork(uow)
	ctx, shopID := createWalletTestContext()
	shopUUID := uuid.MustParse(shopID)
	wallet := entity.NewMerchantWallet(shopUUID)
	wallet.BalanceCents = 100000

	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasWalletTxCtx(t, txCtx)
		return wallet, nil
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.WalletTransaction) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})

	resp, err := uc.DebitCommission(ctx, shopID, 15000, "order", "order-uow-2")

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, entity.WalletTxCommissionDebit, resp.TransactionType)
	assert.Equal(t, int64(15000), resp.AmountCents)
	assert.Equal(t, int64(85000), resp.BalanceAfterCents)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestReleaseHeldWalletUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakeWalletUnitOfWork{}

	uc := walletusecase.NewReleaseHeldWalletUsecase(walletRepo, txnRepo, nil).WithUnitOfWork(uow)
	ctx, shopID := createWalletTestContext()
	shopUUID := uuid.MustParse(shopID)
	wallet := entity.NewMerchantWallet(shopUUID)
	wallet.BalanceCents = 50000
	wallet.HeldCents = 20000

	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasWalletTxCtx(t, txCtx)
		return wallet, nil
	})
	walletRepo.EXPECT().ReleaseHeld(gomock.Any(), shopUUID, int64(10000)).DoAndReturn(func(txCtx context.Context, _ uuid.UUID, _ int64) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})

	resp, err := uc.Execute(ctx, &walletusecase.ReleaseHeldWalletRequest{
		ShopID:      shopID,
		AmountCents: 10000,
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, int64(10000), resp.ReleasedCents)
	assert.Equal(t, int64(10000), resp.HeldCents)
	assert.Equal(t, int64(40000), resp.AvailableCents)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestFreezeAccountUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	freezeRepo := mockrepo.NewMockAccountFreezeRepository(ctrl)
	uow := &fakeWalletUnitOfWork{}

	uc := walletusecase.NewFreezeAccountUsecase(walletRepo, freezeRepo, nil).WithUnitOfWork(uow)
	ctx, shopID := createWalletTestContext()
	shopUUID := uuid.MustParse(shopID)
	wallet := entity.NewMerchantWallet(shopUUID)

	freezeRepo.EXPECT().FindActiveByShopID(gomock.Any(), shopID).DoAndReturn(func(txCtx context.Context, _ string) (*entity.AccountFreeze, error) {
		assertHasWalletTxCtx(t, txCtx)
		return nil, nil
	})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasWalletTxCtx(t, txCtx)
		return wallet, nil
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	freezeRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, freeze *entity.AccountFreeze) error {
		assertHasWalletTxCtx(t, txCtx)
		freeze.ID = uuid.New().String()
		return nil
	})

	resp, err := uc.FreezeForNegativeBalance(ctx, shopID, 50000)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.WalletIsFrozen)
	assert.Equal(t, entity.FreezeReasonNegativeBalance, resp.Reason)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestUnfreezeAccountUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	freezeRepo := mockrepo.NewMockAccountFreezeRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakeWalletUnitOfWork{}

	uc := walletusecase.NewUnfreezeAccountUsecase(walletRepo, freezeRepo, txnRepo, nil).WithUnitOfWork(uow)
	ctx, shopID := createWalletTestContext()
	shopUUID := uuid.MustParse(shopID)
	wallet := entity.NewMerchantWallet(shopUUID)
	wallet.IsFrozen = true

	freeze := &entity.AccountFreeze{
		ID:             uuid.New().String(),
		ShopID:         shopID,
		AmountDueCents: 25000,
	}

	freezeRepo.EXPECT().FindActiveByShopID(gomock.Any(), shopID).DoAndReturn(func(txCtx context.Context, _ string) (*entity.AccountFreeze, error) {
		assertHasWalletTxCtx(t, txCtx)
		return freeze, nil
	})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasWalletTxCtx(t, txCtx)
		return wallet, nil
	})
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.WalletTransaction) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})
	freezeRepo.EXPECT().UpdateResolution(gomock.Any(), freeze.ID, entity.FreezeResolutionPaid, "admin-1").DoAndReturn(func(txCtx context.Context, _ string, _ entity.FreezeResolution, _ string) error {
		assertHasWalletTxCtx(t, txCtx)
		return nil
	})

	resp, err := uc.Execute(ctx, &walletusecase.UnfreezeAccountRequest{
		ShopID:             shopID,
		DepositAmountCents: 25000,
		Resolution:         entity.FreezeResolutionPaid,
		ResolvedBy:         "admin-1",
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.False(t, resp.WalletIsFrozen)
	assert.Equal(t, entity.FreezeResolutionPaid, resp.Resolution)
	assert.Equal(t, int64(25000), resp.WalletBalanceCents)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

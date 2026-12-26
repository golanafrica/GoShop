package tontineusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRedeemTontineVoucherUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakeTontineUnitOfWork{}

	releaseHeldUC := walletusecase.NewReleaseHeldWalletUsecase(walletRepo, txnRepo, nil)
	uc := tontineusecase.NewRedeemTontineVoucherUsecase(voucherRepo, releaseHeldUC, nil).WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	voucherID := uuid.New().String()
	voucherCode := "TONTINE-UOW-001"
	redeemedBy := "user-uow-1"

	voucher := &entity.TontineVoucher{
		ID:              voucherID,
		ShopID:          shopID.String(),
		VoucherCode:     voucherCode,
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 15000,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	wallet := entity.NewMerchantWallet(shopID)
	wallet.BalanceCents = 50000
	wallet.HeldCents = 15000

	var txCtxs []context.Context

	voucherRepo.EXPECT().FindByCode(gomock.Any(), voucherCode).Return(voucher, nil)
	voucherRepo.EXPECT().Redeem(gomock.Any(), voucherCode, redeemedBy).DoAndReturn(func(txCtx context.Context, _, _ string) error {
		assertHasTontineTxCtx(t, txCtx)
		txCtxs = append(txCtxs, txCtx)
		return nil
	})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasTontineTxCtx(t, txCtx)
		txCtxs = append(txCtxs, txCtx)
		return wallet, nil
	})
	walletRepo.EXPECT().ReleaseHeld(gomock.Any(), shopID, int64(15000)).DoAndReturn(func(txCtx context.Context, _ uuid.UUID, _ int64) error {
		assertHasTontineTxCtx(t, txCtx)
		txCtxs = append(txCtxs, txCtx)
		return nil
	})
	walletRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.MerchantWallet) error {
		assertHasTontineTxCtx(t, txCtx)
		txCtxs = append(txCtxs, txCtx)
		return nil
	})

	resp, err := uc.Execute(ctx, &tontineusecase.RedeemTontineVoucherRequest{
		VoucherCode: voucherCode,
		RedeemedBy:  redeemedBy,
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, voucherCode, resp.VoucherCode)
	assert.Equal(t, "redeemed", resp.Status)
	assert.Equal(t, int64(15000), resp.ReleasedCents)
	assert.Equal(t, int64(0), resp.HeldCents)
	assert.Equal(t, int64(50000), resp.AvailableCents)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
	require.Len(t, txCtxs, 4)
	for _, c := range txCtxs[1:] {
		assert.Equal(t, txCtxs[0], c, "expected voucherRepo.Redeem and releaseHeldUC to share the same txCtx")
	}
}

func TestRedeemTontineVoucherUsecase_WithUnitOfWork_RollsBackWhenReleaseHeldFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	uow := &fakeTontineUnitOfWork{}

	releaseHeldUC := walletusecase.NewReleaseHeldWalletUsecase(walletRepo, txnRepo, nil)
	uc := tontineusecase.NewRedeemTontineVoucherUsecase(voucherRepo, releaseHeldUC, nil).WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	voucherCode := "TONTINE-UOW-FAIL"
	redeemedBy := "user-uow-2"

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     voucherCode,
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 15000,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	wallet := entity.NewMerchantWallet(shopID)
	wallet.BalanceCents = 50000
	wallet.HeldCents = 15000

	voucherRepo.EXPECT().FindByCode(gomock.Any(), voucherCode).Return(voucher, nil)
	voucherRepo.EXPECT().Redeem(gomock.Any(), voucherCode, redeemedBy).DoAndReturn(func(txCtx context.Context, _, _ string) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopID).DoAndReturn(func(txCtx context.Context, _ uuid.UUID) (*entity.MerchantWallet, error) {
		assertHasTontineTxCtx(t, txCtx)
		return wallet, nil
	})
	walletRepo.EXPECT().ReleaseHeld(gomock.Any(), shopID, int64(15000)).DoAndReturn(func(txCtx context.Context, _ uuid.UUID, _ int64) error {
		assertHasTontineTxCtx(t, txCtx)
		return errors.New("release held db error")
	})

	resp, err := uc.Execute(ctx, &tontineusecase.RedeemTontineVoucherRequest{
		VoucherCode: voucherCode,
		RedeemedBy:  redeemedBy,
	})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "failed to release held funds")
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 0, uow.committed)
	assert.Equal(t, 1, uow.rolledBack)
}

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
	"go.uber.org/mock/gomock"
)

// ============================================================
// 🆕 TESTS PR-126 : Sérialisation et gestion des conflits uniques (Reverse Payout)
// ============================================================

func TestProcessPayoutWebhookUsecase_PayoutFailed_LedgerLookupError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	withdrawalRepo := mockrepo.NewMockWithdrawalRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)

	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(withdrawalRepo, walletRepo, txnRepo, txManager)
	ctx := context.Background()

	withdrawalID := uuid.New()
	shopID := uuid.New()
	provRef := "prov-123"

	withdrawal := &entity.Withdrawal{
		ID:          withdrawalID,
		ShopID:      shopID,
		AmountCents: 10000,
		Status:      entity.WithdrawalStatusPending,
	}

	// 1. Lookup initial
	withdrawalRepo.EXPECT().FindByProviderRef(ctx, provRef).Return(withdrawal, nil)

	// 2. Début de transaction
	mockTx := mockrepo.NewMockTx(ctrl)
	txManager.EXPECT().BeginTx(ctx).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()

	// 3. Mocks WithTX (DOIVENT être déclarés avant tout appel à .WithTX dans le code)
	withdrawalRepo.EXPECT().WithTX(mockTx).Return(withdrawalRepo).AnyTimes()
	walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo).AnyTimes() // ✅ C'ÉTAIT CELUI QUI MANQUAIT !
	txnRepo.EXPECT().WithTX(mockTx).Return(txnRepo).AnyTimes()

	// 4. Verrouillage pessimiste
	withdrawalRepo.EXPECT().FindByProviderRefForUpdate(ctx, provRef).Return(withdrawal, nil)

	// 5. 🎯 SCÉNARIO : Erreur SQL lors de la vérification du ledger (avant tout Update)
	txnRepo.EXPECT().FindByReferenceID(ctx, "withdrawal_reversal", withdrawalID.String()).
		Return(nil, errors.New("db connection lost"))

	err := uc.Execute(ctx, provRef, "payout.failed", map[string]interface{}{"errorMessage": "test error"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to check existing reverse")
}

func TestProcessPayoutWebhookUsecase_PayoutFailed_UniqueConflict_MismatchedWinner(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	withdrawalRepo := mockrepo.NewMockWithdrawalRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)

	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(withdrawalRepo, walletRepo, txnRepo, txManager)
	ctx := context.Background()

	withdrawalID := uuid.New()
	shopID := uuid.New() // ✅ FIX : uuid.UUID
	provRef := "prov-123"

	withdrawal := &entity.Withdrawal{
		ID:          withdrawalID,
		ShopID:      shopID,
		AmountCents: 10000,
		Status:      entity.WithdrawalStatusPending,
	}

	withdrawalRepo.EXPECT().FindByProviderRef(ctx, provRef).Return(withdrawal, nil)

	mockTx := mockrepo.NewMockTx(ctrl)
	txManager.EXPECT().BeginTx(ctx).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()

	withdrawalRepo.EXPECT().WithTX(mockTx).Return(withdrawalRepo).AnyTimes()
	withdrawalRepo.EXPECT().FindByProviderRefForUpdate(ctx, provRef).Return(withdrawal, nil)
	withdrawalRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo).AnyTimes()
	wallet := entity.NewMerchantWallet(shopID.String())
	wallet.BalanceCents = 50000
	walletRepo.EXPECT().FindByShopIDForUpdate(ctx, shopID.String()).Return(wallet, nil)
	walletRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	txnRepo.EXPECT().WithTX(mockTx).Return(txnRepo).AnyTimes()
	txnRepo.EXPECT().FindByReferenceID(ctx, "withdrawal_reversal", withdrawalID.String()).
		Return(nil, repository.ErrWalletTransactionNotFound)
	txnRepo.EXPECT().Create(ctx, gomock.Any()).
		Return(errors.New("duplicate key value violates unique constraint (SQLSTATE 23505)"))

	wrongTxn := &entity.WalletTransaction{
		ID:          "wrong-txn-id",
		ShopID:      shopID.String(),
		AmountCents: 99999,
		Status:      entity.WalletTxCompleted,
	}
	txnRepo.EXPECT().FindByReferenceID(ctx, "withdrawal_reversal", withdrawalID.String()).
		Return(wrongTxn, nil)

	err := uc.Execute(ctx, provRef, "payout.failed", map[string]interface{}{"errorMessage": "test error"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting reverse does not match")
}

func TestProcessPayoutWebhookUsecase_PayoutFailed_UniqueConflict_CorrectWinner(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	withdrawalRepo := mockrepo.NewMockWithdrawalRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)

	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(withdrawalRepo, walletRepo, txnRepo, txManager)
	ctx := context.Background()

	withdrawalID := uuid.New()
	shopID := uuid.New() // ✅ FIX : uuid.UUID
	provRef := "prov-123"

	withdrawal := &entity.Withdrawal{
		ID:          withdrawalID,
		ShopID:      shopID,
		AmountCents: 10000,
		Status:      entity.WithdrawalStatusPending,
	}

	withdrawalRepo.EXPECT().FindByProviderRef(ctx, provRef).Return(withdrawal, nil)

	mockTx := mockrepo.NewMockTx(ctrl)
	txManager.EXPECT().BeginTx(ctx).Return(mockTx, nil)
	mockTx.EXPECT().Commit().Return(nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()

	withdrawalRepo.EXPECT().WithTX(mockTx).Return(withdrawalRepo).AnyTimes()
	withdrawalRepo.EXPECT().FindByProviderRefForUpdate(ctx, provRef).Return(withdrawal, nil)
	withdrawalRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	walletRepo.EXPECT().WithTX(mockTx).Return(walletRepo).AnyTimes()
	wallet := entity.NewMerchantWallet(shopID.String())
	wallet.BalanceCents = 50000
	walletRepo.EXPECT().FindByShopIDForUpdate(ctx, shopID.String()).Return(wallet, nil)
	walletRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	txnRepo.EXPECT().WithTX(mockTx).Return(txnRepo).AnyTimes()
	txnRepo.EXPECT().FindByReferenceID(ctx, "withdrawal_reversal", withdrawalID.String()).
		Return(nil, repository.ErrWalletTransactionNotFound)
	txnRepo.EXPECT().Create(ctx, gomock.Any()).
		Return(errors.New("duplicate key value violates unique constraint (SQLSTATE 23505)"))

	correctTxn := &entity.WalletTransaction{
		ID:          "correct-txn-id",
		ShopID:      shopID.String(),
		AmountCents: 10000,
		Status:      entity.WalletTxCompleted,
	}
	txnRepo.EXPECT().FindByReferenceID(ctx, "withdrawal_reversal", withdrawalID.String()).
		Return(correctTxn, nil)

	err := uc.Execute(ctx, provRef, "payout.failed", map[string]interface{}{"errorMessage": "test error"})

	assert.NoError(t, err)
}

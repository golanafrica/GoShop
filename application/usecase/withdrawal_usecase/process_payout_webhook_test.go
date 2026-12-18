package withdrawalusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	withdrawalusecase "Goshop/application/usecase/withdrawal_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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


func TestProcessPayoutWebhook_ConflictingOutcomes(t *testing.T) {
	tests := []struct {
		name     string
		snapshot entity.WithdrawalStatus
		locked   entity.WithdrawalStatus
		event    string
		reason   string
	}{
		{"late failure", entity.WithdrawalStatusSuccess, entity.WithdrawalStatusSuccess, "payout.failed", "previous=success reported=failed"},
		{"concurrent success", entity.WithdrawalStatusProcessing, entity.WithdrawalStatusSuccess, "payout.failed", "previous=success reported=failed"},
		{"late success after reversal", entity.WithdrawalStatusFailed, entity.WithdrawalStatusFailed, "payout.success", "previous=failed reported=success"},
		{"success before compensation", entity.WithdrawalStatusCompensationPending, entity.WithdrawalStatusCompensationPending, "payout.success", "previous=compensation_pending reported=success"},
		{"success after cancellation", entity.WithdrawalStatusCancelled, entity.WithdrawalStatusCancelled, "payout.success", "previous=cancelled reported=success"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			repo := mockrepo.NewMockWithdrawalRepository(ctrl)
			wallet := mockrepo.NewMockMerchantWalletRepository(ctrl)
			ledger := mockrepo.NewMockWalletTransactionRepository(ctrl)
			manager := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)
			uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(repo, wallet, ledger, manager)

			ref := "payout-123"
			operatorID := "operator-123"
			processed := time.Now().UTC().Add(-time.Hour)
			w := &entity.Withdrawal{
				ID: uuid.New(), ShopID: uuid.New(), ProviderRef: &ref,
				Status: tc.locked, AmountCents: 10000, FeesCents: 500,
				NetAmountCents: 9500, OperatorTransactionID: &operatorID, ProcessedAt: &processed,
			}
			snapshot := *w
			snapshot.Status = tc.snapshot
			gomock.InOrder(
				repo.EXPECT().FindByProviderRef(ctx, ref).Return(&snapshot, nil),
				manager.EXPECT().BeginTx(ctx).Return(tx, nil),
				repo.EXPECT().WithTX(tx).Return(repo),
				repo.EXPECT().FindByProviderRefForUpdate(ctx, ref).Return(w, nil),
				repo.EXPECT().Update(ctx, w).DoAndReturn(func(_ context.Context, updated *entity.Withdrawal) error {
					require.Equal(t, entity.WithdrawalStatusReconciliationRequired, updated.Status)
					require.NotNil(t, updated.FailureReason)
					assert.Contains(t, *updated.FailureReason, tc.reason)
					assert.Equal(t, int64(10000), updated.AmountCents)
					assert.Equal(t, int64(500), updated.FeesCents)
					assert.Equal(t, int64(9500), updated.NetAmountCents)
					assert.Equal(t, &operatorID, updated.OperatorTransactionID)
					assert.Equal(t, &processed, updated.ProcessedAt)
					return nil
				}),
				tx.EXPECT().Commit().Return(nil),
			)
			tx.EXPECT().Rollback().Return(nil)
			// No wallet or ledger expectations: any monetary operation fails the test.
			require.NoError(t, uc.Execute(ctx, ref, tc.event, nil))
		})
	}
}

func TestProcessPayoutWebhook_QuarantineReplay(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx := context.Background()
	repo := mockrepo.NewMockWithdrawalRepository(ctrl)
	manager := mockrepo.NewMockTxManager(ctrl)
	tx := mockrepo.NewMockTx(ctrl)
	uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(repo, nil, nil, manager)
	ref := "payout-123"
	w := &entity.Withdrawal{ID: uuid.New(), Status: entity.WithdrawalStatusSuccess}
	require.NoError(t, w.MarkPayoutOutcomeConflict(entity.WithdrawalStatusFailed))
	for _, event := range []string{"payout.failed", "payout.success", "payout.failed"} {
		gomock.InOrder(
			repo.EXPECT().FindByProviderRef(ctx, ref).Return(w, nil),
			manager.EXPECT().BeginTx(ctx).Return(tx, nil),
			repo.EXPECT().WithTX(tx).Return(repo),
			repo.EXPECT().FindByProviderRefForUpdate(ctx, ref).Return(w, nil),
			tx.EXPECT().Rollback().Return(nil),
		)
		require.NoError(t, uc.Execute(ctx, ref, event, nil))
		require.True(t, w.HasPayoutOutcomeConflict())
	}
}

func TestProcessPayoutWebhook_ConflictPersistenceFailure(t *testing.T) {
	for _, failingOperation := range []string{"update", "commit"} {
		t.Run(failingOperation, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			repo := mockrepo.NewMockWithdrawalRepository(ctrl)
			manager := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)
			ref := "payout-123"
			w := &entity.Withdrawal{ID: uuid.New(), Status: entity.WithdrawalStatusSuccess}
			uc := withdrawalusecase.NewProcessPayoutWebhookUsecase(repo, nil, nil, manager)
			dbErr := errors.New("database unavailable")
			repo.EXPECT().FindByProviderRef(ctx, ref).Return(w, nil)
			manager.EXPECT().BeginTx(ctx).Return(tx, nil)
			repo.EXPECT().WithTX(tx).Return(repo)
			repo.EXPECT().FindByProviderRefForUpdate(ctx, ref).Return(w, nil)
			if failingOperation == "update" {
				repo.EXPECT().Update(ctx, w).Return(dbErr)
			} else {
				repo.EXPECT().Update(ctx, w).Return(nil)
				tx.EXPECT().Commit().Return(dbErr)
			}
			tx.EXPECT().Rollback().Return(nil)
			require.ErrorIs(t, uc.Execute(ctx, ref, "payout.failed", nil), dbErr)
		})
	}
}

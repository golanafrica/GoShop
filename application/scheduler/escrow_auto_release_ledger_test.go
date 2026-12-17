package scheduler

import (
	"context"
	"database/sql"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestEscrowAutoRelease_LedgerMatchesBalanceDelta(t *testing.T) {
	const gross int64 = 10000
	const initialBalance int64 = 20000
	tests := []struct {
		name     string
		debt     int64
		wantNet  int64
		wantDebt int64
	}{
		{name: "no debt", debt: 0, wantNet: 10000, wantDebt: 0},
		{name: "partial debt sweep", debt: 3000, wantNet: 7000, wantDebt: 0},
		{name: "full debt sweep", debt: 10000, wantNet: 0, wantDebt: 0},
		{name: "debt exceeds credit", debt: 12000, wantNet: 0, wantDebt: 2000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			shopID := uuid.New()
			shop := &entity.Shop{ID: shopID}
			proofID := uuid.NewString()
			escrowID := uuid.NewString()
			wallet := entity.NewMerchantWallet(shopID.String())
			wallet.BalanceCents = initialBalance
			wallet.DebtCents = tt.debt

			shopRepo := mockrepo.NewMockShopRepository(ctrl)
			escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
			walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
			ledgerRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
			manager := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)

			ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, "escrow_auto_release", proofID).
				Return(nil, repository.ErrWalletTransactionNotFound)
			shopRepo.EXPECT().FindByID(ctx, shopID).Return(shop, nil)
			manager.EXPECT().BeginTx(ctx).Return(tx, nil)
			escrowRepo.EXPECT().WithTX(tx).Return(escrowRepo)
			escrowRepo.EXPECT().ClaimRelease(ctx, escrowID, entity.EscrowAccountFundsHeld, gross).
				Return(true, nil)
			walletRepo.EXPECT().WithTX(tx).Return(walletRepo).Times(2)
			walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopID.String()).Return(wallet, nil)

			var ledgerDelta int64
			ledgerRepo.EXPECT().WithTX(tx).Return(ledgerRepo).Times(1)
			// Exactly one write: an additional negative sweep row fails this test.
			ledgerRepo.EXPECT().Create(gomock.Any(), gomock.Any()).
				DoAndReturn(func(writeCtx context.Context, entry *entity.WalletTransaction) error {
					actualShop, err := tenant.FromContext(writeCtx)
					require.NoError(t, err)
					require.Equal(t, shopID, actualShop.ID)
					require.Equal(t, entity.WalletTxSaleCredit, entry.TransactionType)
					require.Equal(t, entity.WalletTxCompleted, entry.Status)
					require.Equal(t, shopID.String(), entry.ShopID)
					require.Equal(t, tt.wantNet, entry.AmountCents)
					require.NotNil(t, entry.GrossAmountCents)
					require.Equal(t, gross, *entry.GrossAmountCents)
					require.Equal(t, tt.debt-tt.wantDebt, *entry.GrossAmountCents-entry.AmountCents)
					require.NotNil(t, entry.ReferenceType)
					require.Equal(t, "escrow_auto_release", *entry.ReferenceType)
					require.NotNil(t, entry.ReferenceID)
					require.Equal(t, proofID, *entry.ReferenceID)
					require.Equal(t, initialBalance+tt.wantNet, entry.BalanceAfterCents)
					ledgerDelta += entry.AmountCents
					return nil
				}).Times(1)
			gomock.InOrder(
				walletRepo.EXPECT().Update(gomock.Any(), wallet).DoAndReturn(
					func(_ context.Context, updated *entity.MerchantWallet) error {
						require.Equal(t, initialBalance+tt.wantNet, updated.BalanceCents)
						require.Equal(t, tt.wantDebt, updated.DebtCents)
						require.Equal(t, updated.BalanceCents-initialBalance, ledgerDelta)
						return nil
					}),
				tx.EXPECT().Commit().Return(nil),
				tx.EXPECT().Rollback().Return(sql.ErrTxDone),
			)

			s := &EscrowAutoReleaseScheduler{
				shopRepo: shopRepo, escrowRepo: escrowRepo, walletRepo: walletRepo,
				walletTxnRepo: ledgerRepo, txManager: manager, logger: zerolog.Nop(),
			}
			require.NoError(t, s.creditMerchantWallet(
				ctx, shopID.String(), gross, 0, proofID, escrowID, entity.EscrowAccountFundsHeld,
			))
		})
	}
}

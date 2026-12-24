package scheduler

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestEscrowAutoRelease_FailedClaimRequiresLedgerEvidence(t *testing.T) {
	const gross int64 = 10000
	refType := "escrow_auto_release"
	tests := []struct {
		name           string
		status         entity.EscrowAccountStatus
		releasedAmount int64
		marker         string
		wantError      string
	}{
		{name: "disputed", status: entity.EscrowAccountDisputed, wantError: "invalid state"},
		{name: "refunded", status: entity.EscrowAccountRefunded, wantError: "invalid state"},
		{name: "partial release", status: entity.EscrowAccountPartialRelease, wantError: "invalid state"},
		{name: "released amount mismatch", status: entity.EscrowAccountFullyReleased, releasedAmount: gross - 1, wantError: "released amount mismatch"},
		{name: "released but no marker", status: entity.EscrowAccountFullyReleased, releasedAmount: gross, marker: "missing", wantError: "without verified wallet marker"},
		{name: "released but query failed", status: entity.EscrowAccountFullyReleased, releasedAmount: gross, marker: "db error", wantError: "without verified wallet marker"},
		{name: "released with wrong marker type", status: entity.EscrowAccountFullyReleased, releasedAmount: gross, marker: "bad type", wantError: "transaction type is not sale credit"},
		{name: "released with wrong marker amount", status: entity.EscrowAccountFullyReleased, releasedAmount: gross, marker: "bad amount", wantError: "amount mismatch"},
		{name: "released with full debt sweep marker", status: entity.EscrowAccountFullyReleased, releasedAmount: gross, marker: "valid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			shopID := uuid.New()
			proofID := uuid.NewString()
			escrowID := uuid.NewString()
			shopRepo := mockrepo.NewMockShopRepository(ctrl)
			escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
			ledgerRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
			manager := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)

			ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, refType, proofID).
				Return(nil, repository.ErrWalletTransactionNotFound)
			shopRepo.EXPECT().FindByID(ctx, shopID).Return(&entity.Shop{ID: shopID}, nil)
			manager.EXPECT().BeginTx(ctx).Return(tx, nil)
			escrowRepo.EXPECT().WithTX(tx).Return(escrowRepo)
			// Even when the initial read observed a disputed/refunded/released status,
			// the conditional update may only claim funds_held.
			escrowRepo.EXPECT().ClaimRelease(ctx, escrowID, entity.EscrowAccountFundsHeld, gross).
				Return(false, nil)
			escrowRepo.EXPECT().FindByIDForUpdate(ctx, escrowID).
				Return(&entity.EscrowAccount{
					ID: uuid.MustParse(escrowID), Status: tt.status, ReleasedAmountCents: tt.releasedAmount,
				}, nil)
			if tt.marker != "" {
				ledgerRepo.EXPECT().WithTX(tx).Return(ledgerRepo)
				switch tt.marker {
				case "missing":
					ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, refType, proofID).
						Return(nil, repository.ErrWalletTransactionNotFound)
				case "db error":
					ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, refType, proofID).
						Return(nil, errors.New("database unavailable"))
				default:
					markerGross := gross
					winner := &entity.WalletTransaction{
						ID: uuid.NewString(), ShopID: shopID, TransactionType: entity.WalletTxSaleCredit,
						Status: entity.WalletTxCompleted, AmountCents: 0, GrossAmountCents: &markerGross,
						ReferenceType: &refType, ReferenceID: &proofID,
					}
					if tt.marker == "bad type" {
						winner.TransactionType = ""
					}
					if tt.marker == "bad amount" {
						markerGross--
					}
					ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, refType, proofID).
						Return(winner, nil)
				}
			}
			// No commit, wallet update, commission, or ledger insert is permitted
			// when this worker has not won the conditional update.
			tx.EXPECT().Rollback().Return(nil)
			s := &EscrowAutoReleaseScheduler{
				shopRepo: shopRepo, escrowRepo: escrowRepo, walletTxnRepo: ledgerRepo,
				txManager: manager, logger: zerolog.Nop(),
			}
			err := s.creditMerchantWallet(ctx, shopID.String(), gross, 0, proofID, escrowID, tt.status)
			if tt.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantError)
			}
		})
	}
}

func TestEscrowAutoRelease_ExistingMarkerRequiresReleasedEscrow(t *testing.T) {
	ctrl := gomock.NewController(t)
	ctx := context.Background()
	shopID := uuid.NewString()
	proofID := uuid.NewString()
	escrowID := uuid.NewString()
	refType := "escrow_auto_release"
	gross := int64(10000)
	ledgerRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	manager := mockrepo.NewMockTxManager(ctrl)
	ledgerRepo.EXPECT().FindByReferenceIDAdmin(ctx, refType, proofID).
		Return(&entity.WalletTransaction{
			ID: uuid.NewString(), ShopID: uuid.MustParse(shopID), TransactionType: entity.WalletTxSaleCredit,
			Status: entity.WalletTxCompleted, AmountCents: gross, GrossAmountCents: &gross,
			ReferenceType: &refType, ReferenceID: &proofID,
		}, nil)
	escrowRepo.EXPECT().FindByID(ctx, escrowID).
		Return(&entity.EscrowAccount{ID: uuid.MustParse(escrowID), Status: entity.EscrowAccountDisputed}, nil)
	s := &EscrowAutoReleaseScheduler{
		escrowRepo: escrowRepo, walletTxnRepo: ledgerRepo, txManager: manager, logger: zerolog.Nop(),
	}
	require.ErrorContains(t, s.creditMerchantWallet(ctx, shopID, gross, 0, proofID, escrowID,
		entity.EscrowAccountDisputed), "escrow validation failed")
}

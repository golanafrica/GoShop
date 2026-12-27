package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// ============================================================
// ESCROW AUTO-RELEASE SCHEDULER
// ============================================================

type EscrowAutoReleaseScheduler struct {
	deliveryProofRepo   repository.DeliveryProofRepository
	escrowRepo          repository.EscrowAccountRepository
	orderRepo           repository.OrderRepository
	tontineVoucherRepo  repository.TontineVoucherRepository
	tontineGroupRepo    repository.TontineGroupRepository
	shopRepo            repository.ShopRepository
	walletRepo          repository.MerchantWalletRepository
	walletTxnRepo       repository.WalletTransactionRepository
	platformRevenueRepo repository.PlatformRevenueRepository
	creditWalletUC      *walletusecase.CreditWalletUsecase
	txManager           repository.TxManager
	uow                 repository.UnitOfWork
	batchSize           int
	maxRetries          int
	logger              zerolog.Logger
}

func NewEscrowAutoReleaseScheduler(
	deliveryProofRepo repository.DeliveryProofRepository,
	escrowRepo repository.EscrowAccountRepository,
	orderRepo repository.OrderRepository,
	tontineVoucherRepo repository.TontineVoucherRepository,
	tontineGroupRepo repository.TontineGroupRepository,
	shopRepo repository.ShopRepository,
	walletRepo repository.MerchantWalletRepository,
	walletTxnRepo repository.WalletTransactionRepository,
	platformRevenueRepo repository.PlatformRevenueRepository,
	creditWalletUC *walletusecase.CreditWalletUsecase,
	txManager repository.TxManager,
	logger zerolog.Logger,
) *EscrowAutoReleaseScheduler {
	return &EscrowAutoReleaseScheduler{
		deliveryProofRepo:   deliveryProofRepo,
		escrowRepo:          escrowRepo,
		orderRepo:           orderRepo,
		tontineVoucherRepo:  tontineVoucherRepo,
		tontineGroupRepo:    tontineGroupRepo,
		shopRepo:            shopRepo,
		walletRepo:          walletRepo,
		walletTxnRepo:       walletTxnRepo,
		platformRevenueRepo: platformRevenueRepo,
		creditWalletUC:      creditWalletUC,
		txManager:           txManager,
		batchSize:           100,
		maxRetries:          3,
		logger:              logger.With().Str("component", "escrow_auto_release_scheduler").Logger(),
	}
}

func (s *EscrowAutoReleaseScheduler) WithUnitOfWork(uow repository.UnitOfWork) *EscrowAutoReleaseScheduler {
	s.uow = uow
	return s
}

func (s *EscrowAutoReleaseScheduler) RunAutoRelease(ctx context.Context) error {
	startTime := time.Now()
	s.logger.Info().
		Time("started_at", startTime).
		Int("batch_size", s.batchSize).
		Msg("Starting escrow auto-release")

	proofs, err := s.deliveryProofRepo.FindAutoReleaseEligible(ctx)
	if err != nil {
		s.logger.Error().Err(err).Msg("Failed to fetch eligible proofs")
		return fmt.Errorf("failed to fetch eligible proofs: %w", err)
	}

	if len(proofs) == 0 {
		s.logger.Info().Msg("No proofs eligible for auto-release")
		return nil
	}

	s.logger.Info().
		Int("proof_count", len(proofs)).
		Msg("Processing auto-release for proofs")

	var releasedCount, skippedCount, failedCount int
	var releasedCents int64

	for _, proof := range proofs {
		released, err := s.processProof(ctx, proof)
		if err != nil {
			s.logger.Error().
				Err(err).
				Str("proof_id", proof.ID).
				Msg("Failed to auto-release proof")
			failedCount++
			continue
		}
		if released == 0 {
			skippedCount++
			continue
		}
		releasedCount++
		releasedCents += released
	}

	duration := time.Since(startTime)
	s.logger.Info().
		Int("released_count", releasedCount).
		Int("skipped_count", skippedCount).
		Int("failed_count", failedCount).
		Int64("released_cents", releasedCents).
		Int("duration_ms", int(duration.Milliseconds())).
		Msg("Escrow auto-release completed")

	if failedCount > 0 {
		return fmt.Errorf("auto-release completed with %d failures", failedCount)
	}

	return nil
}

func (s *EscrowAutoReleaseScheduler) processProof(ctx context.Context, proof *entity.DeliveryProof) (int64, error) {
	itemLogger := s.logger.With().
		Str("proof_id", proof.ID).
		Str("escrow_status", string(proof.EscrowStatus)).
		Logger()

	if !proof.AutoReleaseEligible() {
		return 0, fmt.Errorf("proof not eligible for auto-release (status: %s)", proof.EscrowStatus)
	}

	var shopID string

	if proof.OrderID != nil {
		order, err := s.orderRepo.FindByIDAdmin(ctx, *proof.OrderID)
		if err != nil {
			return 0, fmt.Errorf("failed to find order: %w", err)
		}
		shopID = order.ShopID
	} else if proof.TontineVoucherID != nil {
		voucher, err := s.tontineVoucherRepo.FindByIDAdmin(ctx, *proof.TontineVoucherID)
		if err != nil {
			return 0, fmt.Errorf("failed to find tontine voucher: %w", err)
		}
		if voucher == nil {
			return 0, fmt.Errorf("tontine voucher not found")
		}
		shopID = voucher.ShopID
	} else {
		return 0, fmt.Errorf("proof has no valid reference (order or tontine voucher)")
	}

	itemLogger = itemLogger.With().Str("shop_id", shopID).Logger()

	var escrow *entity.EscrowAccount
	var err error

	if proof.OrderID != nil {
		escrow, err = s.escrowRepo.FindByOrderID(ctx, *proof.OrderID)
		if err != nil {
			return 0, fmt.Errorf("failed to find escrow by order: %w", err)
		}
	} else if proof.TontineVoucherID != nil {
		voucher, err := s.tontineVoucherRepo.FindByIDAdmin(ctx, *proof.TontineVoucherID)
		if err != nil {
			return 0, fmt.Errorf("failed to find tontine voucher for escrow lookup: %w", err)
		}
		if voucher == nil {
			return 0, fmt.Errorf("tontine voucher not found for escrow lookup")
		}

		group, err := s.findTontineGroupByVoucher(ctx, voucher)
		if err != nil {
			return 0, fmt.Errorf("failed to find tontine group: %w", err)
		}

		escrow, err = s.escrowRepo.FindByTontineGroupID(ctx, group.ID)
		if err != nil {
			return 0, fmt.Errorf("failed to find escrow by tontine group: %w", err)
		}
	}

	if escrow == nil {
		return 0, fmt.Errorf("failed to find escrow account")
	}

	itemLogger = itemLogger.With().
		Str("escrow_id", escrow.ID.String()).
		Int64("total_cents", escrow.TotalAmountCents).
		Int64("commission_cents", escrow.CommissionCents).
		Logger()

	merchantAmount := escrow.GetMerchantAmount()

	// 🛡️ CAS TONTINE : crédit wallet géré ailleurs (idempotent). Claim ici uniquement.
	if proof.TontineVoucherID != nil {
		_, err = s.escrowRepo.ClaimRelease(ctx, escrow.ID.String(), entity.EscrowAccountFundsHeld, merchantAmount)
		if err != nil {
			return 0, fmt.Errorf("claim release failed: %w", err)
		}

		itemLogger.Info().Msg("Tontine proof: escrow claimed (or already claimed), ensuring proof is updated")

		proof.EscrowStatus = entity.EscrowReleased
		if err := s.deliveryProofRepo.Update(ctx, proof); err != nil {
			itemLogger.Error().Err(err).
				Str("proof_id", proof.ID).
				Str("escrow_id", escrow.ID.String()).
				Msg("CRITICAL: tontine claim OK but delivery proof update failed")
			return 0, fmt.Errorf("delivery proof update failed after tontine claim: %w", err)
		}
		return merchantAmount, nil
	}

	// 🛡️ CAS ORDER : ClaimRelease + commission + crédit dans la même TX.
	var lastErr error
	var isIdempotentConflict bool

	for attempt := 1; attempt <= s.maxRetries; attempt++ {
		err := s.creditMerchantWallet(ctx, shopID, merchantAmount, escrow.CommissionCents, proof.ID, escrow.ID.String(), escrow.Status)
		if err != nil {
			if strings.Contains(err.Error(), "unique constraint violation on marker") {
				isIdempotentConflict = true
				lastErr = err
				break
			}

			lastErr = err
			itemLogger.Warn().
				Err(err).
				Int("attempt", attempt).
				Msg("Wallet credit attempt failed")
			if attempt < s.maxRetries {
				time.Sleep(time.Duration(attempt*100) * time.Millisecond)
			}
			continue
		}
		lastErr = nil
		break
	}

	if isIdempotentConflict {
		itemLogger.Info().Msg("Verifying winning transaction after unique constraint conflict")
		winner, wErr := s.walletTxnRepo.FindByReferenceIDAdmin(ctx, "escrow_auto_release", proof.ID)
		if wErr != nil {
			if !errors.Is(wErr, repository.ErrWalletTransactionNotFound) {
				return 0, fmt.Errorf("failed to verify winning transaction after conflict (DB error): %w", wErr)
			}
			return 0, fmt.Errorf("unique conflict but winning transaction not found: %w", wErr)
		}

		if err := validateEscrowReleaseTxn(winner, shopID, merchantAmount, "escrow_auto_release", proof.ID); err != nil {
			return 0, fmt.Errorf("unique conflict but winning transaction validation failed: %w", err)
		}

		winnerEscrow, err := s.escrowRepo.FindByID(ctx, escrow.ID.String())
		if err != nil {
			return 0, fmt.Errorf("failed to verify escrow after unique conflict: %w", err)
		}
		if err := validateReleasedEscrow(winnerEscrow, merchantAmount); err != nil {
			return 0, fmt.Errorf("unique conflict but escrow validation failed: %w", err)
		}
		itemLogger.Info().Str("winner_txn_id", winner.ID).Msg("Idempotent success verified")
		lastErr = nil
	}

	if lastErr != nil {
		return 0, fmt.Errorf("failed to credit merchant wallet after %d attempts: %w", s.maxRetries, lastErr)
	}

	proof.EscrowStatus = entity.EscrowReleased
	if err := s.deliveryProofRepo.Update(ctx, proof); err != nil {
		itemLogger.Error().Err(err).
			Str("proof_id", proof.ID).
			Str("escrow_id", escrow.ID.String()).
			Msg("CRITICAL: wallet credited but delivery proof update failed — ledger intact, no blind re-credit")
		return 0, fmt.Errorf("delivery proof update failed after successful wallet credit: %w", err)
	}

	itemLogger.Info().
		Int64("merchant_amount", merchantAmount).
		Msg("Escrow auto-released and merchant wallet credited atomically (debt sweep if any)")

	return merchantAmount, nil
}

// creditMerchantWallet exécute ClaimRelease + commission + crédit wallet dans UNE SEULE TX.
func (s *EscrowAutoReleaseScheduler) creditMerchantWallet(
	ctx context.Context,
	shopID string,
	merchantAmountCents int64,
	commissionCents int64,
	proofID string,
	escrowID string,
	currentEscrowStatus entity.EscrowAccountStatus,
) error {
	const refType = "escrow_auto_release"

	if s.uow == nil && s.txManager == nil {
		return fmt.Errorf("txManager is required for atomic escrow wallet credit (proof=%s)", proofID)
	}

	existing, err := s.walletTxnRepo.FindByReferenceIDAdmin(ctx, refType, proofID)
	if err != nil {
		if !errors.Is(err, repository.ErrWalletTransactionNotFound) {
			return fmt.Errorf("failed to check existing wallet transaction (DB error): %w", err)
		}
	} else if existing != nil {
		if err := validateEscrowReleaseTxn(existing, shopID, merchantAmountCents, refType, proofID); err != nil {
			return fmt.Errorf("existing wallet transaction validation failed: %w", err)
		}
		releasedEscrow, err := s.escrowRepo.FindByID(ctx, escrowID)
		if err != nil {
			return fmt.Errorf("failed to verify escrow for existing wallet marker: %w", err)
		}
		if err := validateReleasedEscrow(releasedEscrow, merchantAmountCents); err != nil {
			return fmt.Errorf("existing wallet marker but escrow validation failed: %w", err)
		}
		s.logger.Info().
			Str("proof_id", proofID).
			Str("existing_txn_id", existing.ID).
			Msg("Wallet already credited for this proof — verified idempotent skip")
		return nil
	}

	shopUUID, err := uuid.Parse(shopID)
	if err != nil {
		return fmt.Errorf("invalid shop UUID: %w", err)
	}
	shop, err := s.shopRepo.FindByID(ctx, shopUUID)
	if err != nil {
		return fmt.Errorf("failed to find shop for wallet credit: %w", err)
	}
	shopCtx := tenant.WithTenant(ctx, shop)
	if s.uow != nil {
		var (
			netToBalance int64
			swept        int64
			balanceAfter int64
			alreadyDone  bool
		)
		if err := s.uow.WithinTx(ctx, func(txCtx context.Context) error {
			txShopCtx := tenant.WithTenant(txCtx, shop)

			claimed, err := s.escrowRepo.ClaimRelease(txCtx, escrowID, entity.EscrowAccountFundsHeld, merchantAmountCents)
			if err != nil {
				return fmt.Errorf("claim release failed in tx: %w", err)
			}

			if !claimed {
				lockedEscrow, err := s.escrowRepo.FindByIDForUpdate(txCtx, escrowID)
				if err != nil {
					return fmt.Errorf("failed to re-read escrow with lock after failed claim: %w", err)
				}
				if lockedEscrow == nil {
					return fmt.Errorf("escrow release aborted: escrow not found after failed claim")
				}
				if lockedEscrow.Status == entity.EscrowAccountFullyReleased {
					if err := validateReleasedEscrow(lockedEscrow, merchantAmountCents); err != nil {
						return fmt.Errorf("released escrow validation failed: %w", err)
					}
					winner, err := s.walletTxnRepo.FindByReferenceIDAdmin(txCtx, refType, proofID)
					if err != nil {
						return fmt.Errorf("released escrow without verified wallet marker: %w", err)
					}
					if err := validateEscrowReleaseTxn(winner, shopID, merchantAmountCents, refType, proofID); err != nil {
						return fmt.Errorf("released escrow marker validation failed: %w", err)
					}
					s.logger.Info().
						Str("proof_id", proofID).
						Str("escrow_id", escrowID).
						Str("winner_txn_id", winner.ID).
						Msg("Escrow already released with verified wallet marker")
					alreadyDone = true
					return nil
				}

				s.logger.Error().
					Str("proof_id", proofID).
					Str("escrow_id", escrowID).
					Str("current_status", string(lockedEscrow.Status)).
					Str("observed_status", string(currentEscrowStatus)).
					Str("expected_status", string(entity.EscrowAccountFundsHeld)).
					Msg("SECURITY BLOCK: Escrow release claim failed and state is not 'released'. Aborting to prevent double/unauthorized credit.")

				return fmt.Errorf("escrow release aborted: invalid state for release (current status: %s)", lockedEscrow.Status)
			}

			if commissionCents > 0 {
				if s.platformRevenueRepo == nil {
					return fmt.Errorf("platform revenue repository is not configured, aborting escrow release to prevent commission loss (proof=%s)", proofID)
				}
				const commRefType = "escrow_auto_release_commission"
				if err := s.platformRevenueRepo.CreditRevenue(txCtx, commissionCents, commRefType, proofID); err != nil {
					return fmt.Errorf("failed to credit platform commission in tx: %w", err)
				}
				s.logger.Info().
					Str("proof_id", proofID).
					Int64("commission_cents", commissionCents).
					Msg("Platform revenue credited atomically")
			}

			wallet, err := s.walletRepo.FindByShopIDForUpdate(txShopCtx, shopUUID)
			if err != nil {
				if errors.Is(err, repository.ErrWalletNotFound) {
					wallet = entity.NewMerchantWallet(shopUUID)
					if err := s.walletRepo.Create(txShopCtx, wallet); err != nil {
						return fmt.Errorf("failed to create merchant wallet: %w", err)
					}
				} else {
					return fmt.Errorf("failed to find merchant wallet: %w", err)
				}
			}

			netToBalance, swept, err = wallet.CreditWithDebtSweep(merchantAmountCents)
			if err != nil {
				return fmt.Errorf("failed to credit wallet with debt sweep: %w", err)
			}

			refTypeCopy := refType
			desc := fmt.Sprintf("Auto-release (Proof: %s, Escrow: %s) gross=%d net=%d swept=%d",
				proofID, escrowID, merchantAmountCents, netToBalance, swept)

			markerTxn := &entity.WalletTransaction{
				ID:                uuid.New().String(),
				ShopID:            shopUUID,
				TransactionType:   entity.WalletTxSaleCredit,
				AmountCents:       netToBalance,
				GrossAmountCents:  &merchantAmountCents,
				BalanceAfterCents: wallet.BalanceCents,
				ReferenceType:     &refTypeCopy,
				ReferenceID:       &proofID,
				Description:       &desc,
				Status:            entity.WalletTxCompleted,
				CreatedAt:         time.Now().UTC(),
			}

			if err := s.walletTxnRepo.Create(txShopCtx, markerTxn); err != nil {
				if isUniqueViolation(err) {
					return fmt.Errorf("unique constraint violation on marker: %w", err)
				}
				return fmt.Errorf("failed to create wallet transaction marker: %w", err)
			}

			if err := s.walletRepo.Update(txShopCtx, wallet); err != nil {
				return fmt.Errorf("failed to update wallet balance: %w", err)
			}
			balanceAfter = wallet.BalanceCents
			return nil
		}); err != nil {
			return err
		}
		if alreadyDone {
			return nil
		}

		s.logger.Info().
			Str("proof_id", proofID).
			Str("shop_id", shopID).
			Int64("gross_cents", merchantAmountCents).
			Int64("commission_cents", commissionCents).
			Int64("net_to_balance", netToBalance).
			Int64("swept_cents", swept).
			Int64("balance_cents", balanceAfter).
			Msg("Commission + Wallet credited atomically with debt sweep")
		return nil
	}

	tx, txErr := s.txManager.BeginTx(ctx)
	if txErr != nil {
		return fmt.Errorf("failed to begin tx: %w", txErr)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			s.logger.Error().Err(rbErr).Str("proof_id", proofID).Msg("unexpected error during transaction rollback")
		}
	}()

	escrowRepoTx := s.escrowRepo.WithTX(tx)
	// Only a held escrow may be auto-released. The observed status is not authorization.
	claimed, err := escrowRepoTx.ClaimRelease(ctx, escrowID, entity.EscrowAccountFundsHeld, merchantAmountCents)
	if err != nil {
		return fmt.Errorf("claim release failed in tx: %w", err)
	}

	// 🆕 P0-04 FIX : Le claim a échoué. NE PAS FORCER LE CRÉDIT.
	// Relire l'escrow avec un verrou exclusif pour comprendre pourquoi le claim a échoué.
	if !claimed {
		lockedEscrow, err := escrowRepoTx.FindByIDForUpdate(ctx, escrowID)
		if err != nil {
			return fmt.Errorf("failed to re-read escrow with lock after failed claim: %w", err)
		}

		if lockedEscrow == nil {
			return fmt.Errorf("escrow release aborted: escrow not found after failed claim")
		}

		// A released status alone proves neither wallet credit nor idempotency.
		// The claim and the winning marker must agree, while holding the escrow lock.
		if lockedEscrow.Status == entity.EscrowAccountFullyReleased {
			if err := validateReleasedEscrow(lockedEscrow, merchantAmountCents); err != nil {
				return fmt.Errorf("released escrow validation failed: %w", err)
			}
			winner, err := s.walletTxnRepo.WithTX(tx).FindByReferenceIDAdmin(ctx, refType, proofID)
			if err != nil {
				return fmt.Errorf("released escrow without verified wallet marker: %w", err)
			}
			if err := validateEscrowReleaseTxn(winner, shopID, merchantAmountCents, refType, proofID); err != nil {
				return fmt.Errorf("released escrow marker validation failed: %w", err)
			}
			s.logger.Info().
				Str("proof_id", proofID).
				Str("escrow_id", escrowID).
				Str("winner_txn_id", winner.ID).
				Msg("Escrow already released with verified wallet marker")
			return nil
		}

		s.logger.Error().
			Str("proof_id", proofID).
			Str("escrow_id", escrowID).
			Str("current_status", string(lockedEscrow.Status)).
			Str("observed_status", string(currentEscrowStatus)).
			Str("expected_status", string(entity.EscrowAccountFundsHeld)).
			Msg("SECURITY BLOCK: Escrow release claim failed and state is not 'released'. Aborting to prevent double/unauthorized credit.")

		return fmt.Errorf("escrow release aborted: invalid state for release (current status: %s)", lockedEscrow.Status)
	}

	if commissionCents > 0 {
		if s.platformRevenueRepo == nil {
			return fmt.Errorf("platform revenue repository is not configured, aborting escrow release to prevent commission loss (proof=%s)", proofID)
		}

		const commRefType = "escrow_auto_release_commission"

		txRepo, ok := s.platformRevenueRepo.(interface {
			WithTx(repository.Tx) repository.PlatformRevenueRepository
		})
		if !ok {
			return fmt.Errorf("platform revenue repository does not support WithTx, aborting to prevent accounting divergence (proof=%s)", proofID)
		}

		if err := txRepo.WithTx(tx).CreditRevenue(ctx, commissionCents, commRefType, proofID); err != nil {
			return fmt.Errorf("failed to credit platform commission in tx: %w", err)
		}

		s.logger.Info().
			Str("proof_id", proofID).
			Int64("commission_cents", commissionCents).
			Msg("Platform revenue credited atomically")
	}

	wallet, err := s.walletRepo.WithTX(tx).FindByShopIDForUpdate(shopCtx, shopUUID)
	if err != nil {
		if errors.Is(err, repository.ErrWalletNotFound) {
			wallet = entity.NewMerchantWallet(shopUUID)
			if err := s.walletRepo.WithTX(tx).Create(shopCtx, wallet); err != nil {
				return fmt.Errorf("failed to create merchant wallet: %w", err)
			}
		} else {
			return fmt.Errorf("failed to find merchant wallet: %w", err)
		}
	}

	netToBalance, swept, err := wallet.CreditWithDebtSweep(merchantAmountCents)
	if err != nil {
		return fmt.Errorf("failed to credit wallet with debt sweep: %w", err)
	}

	refTypeCopy := refType
	desc := fmt.Sprintf("Auto-release (Proof: %s, Escrow: %s) gross=%d net=%d swept=%d",
		proofID, escrowID, merchantAmountCents, netToBalance, swept)

	markerTxn := &entity.WalletTransaction{
		ID:                uuid.New().String(),
		ShopID:            shopUUID,
		TransactionType:   entity.WalletTxSaleCredit,
		AmountCents:       netToBalance,
		GrossAmountCents:  &merchantAmountCents,
		BalanceAfterCents: wallet.BalanceCents,
		ReferenceType:     &refTypeCopy,
		ReferenceID:       &proofID,
		Description:       &desc,
		Status:            entity.WalletTxCompleted,
		CreatedAt:         time.Now().UTC(),
	}

	if err := s.walletTxnRepo.WithTX(tx).Create(shopCtx, markerTxn); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("unique constraint violation on marker: %w", err)
		}
		return fmt.Errorf("failed to create wallet transaction marker: %w", err)
	}

	// CreditWithDebtSweep a déjà soustrait swept du crédit brut.
	// Le marqueur net ci-dessus est l'unique variation de balance_cents :
	// une écriture debt_sweep négative supplémentaire compterait la dette deux fois.
	// Le sweep reste traçable via gross_amount_cents - amount_cents.

	if err := s.walletRepo.WithTX(tx).Update(shopCtx, wallet); err != nil {
		return fmt.Errorf("failed to update wallet balance: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit tx: %w", err)
	}

	s.logger.Info().
		Str("proof_id", proofID).
		Str("shop_id", shopID).
		Int64("gross_cents", merchantAmountCents).
		Int64("commission_cents", commissionCents).
		Int64("net_to_balance", netToBalance).
		Int64("swept_cents", swept).
		Int64("balance_cents", wallet.BalanceCents).
		Msg("Commission + Wallet credited atomically with debt sweep")

	return nil
}

// validateReleasedEscrow checks the release status and recorded merchant amount.
func validateReleasedEscrow(escrow *entity.EscrowAccount, expectedAmountCents int64) error {
	if escrow == nil {
		return fmt.Errorf("escrow is nil")
	}
	if escrow.Status != entity.EscrowAccountFullyReleased {
		return fmt.Errorf("escrow status is not released (status=%s)", escrow.Status)
	}
	if escrow.ReleasedAmountCents != expectedAmountCents {
		return fmt.Errorf("released amount mismatch (existing=%d, expected=%d)", escrow.ReleasedAmountCents, expectedAmountCents)
	}
	return nil
}

func validateEscrowReleaseTxn(
	txn *entity.WalletTransaction,
	expectedShopID string,
	expectedAmountCents int64,
	expectedRefType string,
	expectedRefID string,
) error {
	if txn == nil {
		return fmt.Errorf("transaction is nil")
	}
	if txn.Status != entity.WalletTxCompleted {
		return fmt.Errorf("transaction status is not completed (status=%s)", txn.Status)
	}
	if txn.TransactionType != entity.WalletTxSaleCredit {
		return fmt.Errorf("transaction type is not sale credit (type=%s)", txn.TransactionType)
	}
	if txn.ShopID.String() != expectedShopID {
		return fmt.Errorf("shop_id mismatch (existing=%s, expected=%s)", txn.ShopID.String(), expectedShopID)
	}

	// Legacy net may equal expected gross purely because debt was swept from
	// a larger historical credit. Only an explicit gross is financial evidence.
	if txn.GrossAmountCents == nil {
		return fmt.Errorf("missing gross amount on legacy transaction — manual reconciliation required")
	}
	actualAmount := *txn.GrossAmountCents
	if actualAmount != expectedAmountCents {
		return fmt.Errorf("amount mismatch (existing=%d, expected=%d)", actualAmount, expectedAmountCents)
	}
	if txn.AmountCents < 0 || txn.AmountCents > actualAmount {
		return fmt.Errorf("invalid net amount (net=%d, gross=%d) — manual reconciliation required", txn.AmountCents, actualAmount)
	}

	if txn.ReferenceType == nil || *txn.ReferenceType != expectedRefType {
		return fmt.Errorf("reference_type mismatch")
	}
	if txn.ReferenceID == nil || *txn.ReferenceID != expectedRefID {
		return fmt.Errorf("reference_id mismatch")
	}
	return nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "uq_wallet_txn_ref_completed") ||
		strings.Contains(msg, "23505")
}

func (s *EscrowAutoReleaseScheduler) findTontineGroupByVoucher(
	ctx context.Context,
	voucher *entity.TontineVoucher,
) (*entity.TontineGroup, error) {
	if voucher.GroupID == "" {
		return nil, fmt.Errorf("voucher has no group_id")
	}

	group, err := s.tontineGroupRepo.FindByID(ctx, voucher.GroupID)
	if err != nil {
		return nil, fmt.Errorf("failed to find tontine group %s: %w", voucher.GroupID, err)
	}

	return group, nil
}

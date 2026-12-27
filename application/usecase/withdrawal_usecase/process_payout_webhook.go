package withdrawalusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// ProcessPayoutWebhookUsecase traite les webhooks de retrait (Cash-Out) de YengaPay.
type ProcessPayoutWebhookUsecase struct {
	withdrawalRepo repository.WithdrawalRepository
	walletRepo     repository.MerchantWalletRepository
	txnRepo        repository.WalletTransactionRepository
	txManager      repository.TxManager
uow            repository.UnitOfWork
}

func NewProcessPayoutWebhookUsecase(
	withdrawalRepo repository.WithdrawalRepository,
	walletRepo repository.MerchantWalletRepository,
	txnRepo repository.WalletTransactionRepository,
	txManager repository.TxManager,
) *ProcessPayoutWebhookUsecase {
	return &ProcessPayoutWebhookUsecase{
		withdrawalRepo: withdrawalRepo,
		walletRepo:     walletRepo,
		txnRepo:        txnRepo,
		txManager:      txManager,
	}
}

func (uc *ProcessPayoutWebhookUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ProcessPayoutWebhookUsecase {
	uc.uow = uow
	return uc
}

// Execute traite payout.success | payout.failed.
func (uc *ProcessPayoutWebhookUsecase) Execute(
	ctx context.Context,
	providerRef string,
	eventType string,
	yengaPayload map[string]interface{},
) error {
	logger := zerolog.Ctx(ctx)

	logger.Info().
		Str("provider_ref", providerRef).
		Str("event_type", eventType).
		Msg("Processing YengaPay payout webhook")

	if strings.TrimSpace(providerRef) == "" {
		return fmt.Errorf("provider_ref is required")
	}
	var reported entity.WithdrawalStatus
	switch eventType {
	case "payout.success":
		reported = entity.WithdrawalStatusSuccess
	case "payout.failed":
		reported = entity.WithdrawalStatusFailed
	default:
		return fmt.Errorf("unsupported payout event type")
	}

	// 1. Lookup hors TX (fast path)
	withdrawal, err := uc.withdrawalRepo.FindByProviderRef(ctx, providerRef)
	if err != nil {
		logger.Error().Err(err).Str("provider_ref", providerRef).Msg("Withdrawal not found for webhook")
		return fmt.Errorf("withdrawal not found: %w", err)
	}

	// Never decide from the unlocked snapshot: SUCCESS can be corrected to
	// FAILED, and a simultaneous event may change the state before locking.
	if withdrawal == nil {
		return fmt.Errorf("withdrawal not found")
	}
	if uc.uow != nil {
		return uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			_, err := uc.executeInTx(txCtx, logger, providerRef, eventType, reported, yengaPayload, uc.withdrawalRepo, nil)
				return err
	})
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			logger.Error().Err(err).Msg("unexpected error during transaction rollback")
		}
	}()

	shouldCommit, err := uc.executeInTx(ctx, logger, providerRef, eventType, reported, yengaPayload, uc.withdrawalRepo.WithTX(tx), tx)
		if err != nil {
	return err
	}
		if !shouldCommit {
		return nil
	}
if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

func (uc *ProcessPayoutWebhookUsecase) executeInTx(
	ctx context.Context,
	logger *zerolog.Logger,
	providerRef string,
	eventType string,
	reported entity.WithdrawalStatus,
	yengaPayload map[string]interface{},
	withdrawalRepoTx repository.WithdrawalRepository,
	tx repository.Tx,
	
) (bool, error) {
	// 3. Relecture sous TX avec VERROUILLAGE PESSIMISTE
	withdrawal, err := withdrawalRepoTx.FindByProviderRefForUpdate(ctx, providerRef)
	if err != nil {
		return false, fmt.Errorf("withdrawal not found in tx: %w", err)
	}

	if withdrawal == nil {
		return false, fmt.Errorf("withdrawal not found in tx")
	}

	// Contradictory outcomes need durable manual reconciliation. The payout
	// provider may report SUCCESS then FAILED. Never credit automatically from
	// that correction or lose the original operator ID / processed timestamp.
	previous := withdrawal.Status
	switch previous {
	case entity.WithdrawalStatusSuccess, entity.WithdrawalStatusFailed,
		entity.WithdrawalStatusCancelled, entity.WithdrawalStatusCompensationPending:
		conflict := (previous == entity.WithdrawalStatusSuccess && reported == entity.WithdrawalStatusFailed) ||
			((previous == entity.WithdrawalStatusFailed || previous == entity.WithdrawalStatusCancelled ||
				previous == entity.WithdrawalStatusCompensationPending) && reported == entity.WithdrawalStatusSuccess)
		if conflict {
			if err := withdrawal.MarkPayoutOutcomeConflict(reported); err != nil {
				return false, err
			}
			if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
				return false, fmt.Errorf("failed to persist payout outcome conflict: %w", err)
			}
	
			logger.Error().
				Str("withdrawal_id", withdrawal.ID.String()).
				Str("previous_status", string(previous)).
				Str("reported_status", string(reported)).
				Msg("Payout outcome conflict requires manual reconciliation; no wallet mutation")
			return true, nil
		}
		if previous != entity.WithdrawalStatusCompensationPending {
			return false, nil // Already terminal without contradictory evidence.
		}
	case entity.WithdrawalStatusReconciliationRequired:
		if withdrawal.HasPayoutOutcomeConflict() {
			return false, nil // Durable quarantine already acknowledged; do not reopen.
		}
		return false, fmt.Errorf("withdrawal requires manual reconciliation")
	}

	switch eventType {
	case "payout.success":
		operatorTxID := extractOperatorTransID(yengaPayload)
		if err := withdrawal.MarkSuccess(
			withdrawal.FeesCents,
			withdrawal.NetAmountCents,
			operatorTxID,
		); err != nil {
			return false, fmt.Errorf("failed to mark withdrawal as success: %w", err)
		}
		if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
			return false, fmt.Errorf("failed to update withdrawal status: %w", err)
		}
		logger.Info().
			Str("withdrawal_id", withdrawal.ID.String()).
			Str("operator_transaction_id", operatorTxID).
			Msg("Withdrawal marked as SUCCESS")

	case "payout.failed":
			if err := uc.handlePayoutFailed(ctx, logger, withdrawal, yengaPayload, withdrawalRepoTx, tx); err != nil {
			return false, err
		}
	}

	
	return true, nil
}

func (uc *ProcessPayoutWebhookUsecase) handlePayoutFailed(
	ctx context.Context,
	logger *zerolog.Logger,
	withdrawal *entity.Withdrawal,
	yengaPayload map[string]interface{},
	withdrawalRepoTx repository.WithdrawalRepository,
	tx repository.Tx,
	
) error {
	walletRepoTx := uc.walletRepo
	txnRepoTx := uc.txnRepo
	if tx != nil {
		if uc.walletRepo != nil {
			walletRepoTx = uc.walletRepo.WithTX(tx)
		}
		if uc.txnRepo != nil {
			txnRepoTx = uc.txnRepo.WithTX(tx)
		}
	}
	// Fail-closed : le ledger est obligatoire
	if txnRepoTx == nil {
		return fmt.Errorf("txnRepo is required for payout reverse — cannot proceed without ledger")
	}

	reason := extractErrorMessage(yengaPayload)
	withdrawalID := withdrawal.ID.String()
	shopID := withdrawal.ShopID.String()
	refundAmount := withdrawal.AmountCents

	if refundAmount <= 0 {
		return fmt.Errorf("invalid withdrawal amount_cents for refund: %d", refundAmount)
	}

	refType := "withdrawal_reversal"

	// 🆕 PR-126 FIX : Vérifier si un reverse existe déjà
	existing, findErr := txnRepoTx.FindByReferenceID(ctx, refType, withdrawalID)
	if findErr != nil && !errors.Is(findErr, repository.ErrWalletTransactionNotFound) {
		return fmt.Errorf("failed to check existing reverse: %w", findErr)
	}

	if existing != nil && existing.Status == entity.WalletTxCompleted {
		// Reverse déjà enregistré — vérifier qu'il correspond
		expectedMatch := existing.AmountCents == refundAmount
		if existing.GrossAmountCents != nil {
			expectedMatch = *existing.GrossAmountCents == refundAmount
		}
		if !expectedMatch || existing.ShopID != withdrawal.ShopID {
			return fmt.Errorf("existing reverse does not match expected amount/shop")
		}
		logger.Info().Msg("Payout reverse already recorded, skipping")

		// On s'assure quand même que le statut du retrait est à jour
		if err := withdrawal.MarkFailed(reason); err != nil {
			logger.Warn().Err(err).Msg("MarkFailed after existing reversal")
		} else if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
			return fmt.Errorf("failed to update withdrawal status: %w", err)
		}
		return nil
	}

	// Marquer le retrait comme failed
	if err := withdrawal.MarkFailed(reason); err != nil {
		return fmt.Errorf("failed to mark withdrawal as failed: %w", err)
	}
	if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
		return fmt.Errorf("failed to update withdrawal status: %w", err)
	}

	// Rembourser le wallet
	wallet, err := walletRepoTx.FindByShopIDForUpdate(ctx, withdrawal.ShopID)
	if err != nil {
		return fmt.Errorf("failed to find wallet for refund: %w", err)
	}

	grossAmount := refundAmount
	netToBalance, _, sweepErr := wallet.CreditWithDebtSweep(refundAmount)
	if sweepErr != nil {
		return fmt.Errorf("failed to refund wallet: %w", sweepErr)
	}
	wallet.UpdatedAt = time.Now().UTC()

	if err := walletRepoTx.Update(ctx, wallet); err != nil {
		return fmt.Errorf("failed to refund wallet: %w", err)
	}

	desc := fmt.Sprintf("Payout webhook reverse for withdrawal %s (%s)", withdrawalID, reason)
	reverseTxn := &entity.WalletTransaction{
		ID:                uuid.New().String(),
		ShopID:            withdrawal.ShopID,
		TransactionType:   entity.WalletTxDeposit,
		AmountCents:       netToBalance,
		GrossAmountCents:  &grossAmount,
		BalanceAfterCents: wallet.BalanceCents,
		ReferenceType:     &refType,
		ReferenceID:       &withdrawalID,
		Description:       &desc,
		Status:            entity.WalletTxCompleted,
	}

	if createErr := txnRepoTx.Create(ctx, reverseTxn); createErr != nil {
		msg := strings.ToLower(createErr.Error())
		if strings.Contains(msg, "duplicate key") ||
			strings.Contains(msg, "unique constraint") ||
			strings.Contains(msg, "23505") {

			return fmt.Errorf("concurrent payout reverse unique violation, caller should rollback and retry: %w", createErr)
		}
		return fmt.Errorf("failed to create reverse: %w", createErr)
	}

	logger.Warn().
		Str("withdrawal_id", withdrawalID).
		Str("shop_id", shopID).
		Int64("refunded_amount", refundAmount).
		Int64("balance_after", wallet.BalanceCents).
		Str("reason", reason).
		Msg("Withdrawal FAILED, merchant wallet refunded + ledger withdrawal_reversal")

	return nil
}

func extractOperatorTransID(payload map[string]interface{}) string {
	if payload == nil {
		return ""
	}
	keys := []string{
		"operatorTransId",
		"operator_transaction_id",
		"operator_trans_id",
		"operatorTransactionId",
	}
	for _, k := range keys {
		if id, ok := payload[k].(string); ok && id != "" {
			return id
		}
	}
	return ""
}

func extractErrorMessage(payload map[string]interface{}) string {
	if payload == nil {
		return "Unknown error from provider"
	}
	if msg, ok := payload["errorMessage"].(string); ok && msg != "" {
		return msg
	}
	if msg, ok := payload["message"].(string); ok && msg != "" {
		return msg
	}
	return "Unknown error from provider"
}

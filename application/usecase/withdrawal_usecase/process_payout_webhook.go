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

	if providerRef == "" {
		return fmt.Errorf("provider_ref is required")
	}

	// 1. Lookup hors TX (fast path)
	withdrawal, err := uc.withdrawalRepo.FindByProviderRef(ctx, providerRef)
	if err != nil {
		logger.Error().Err(err).Str("provider_ref", providerRef).Msg("Withdrawal not found for webhook")
		return fmt.Errorf("withdrawal not found: %w", err)
	}

	// 2. Idempotence statut
	if withdrawal.Status == entity.WithdrawalStatusSuccess ||
		withdrawal.Status == entity.WithdrawalStatusFailed ||
		withdrawal.Status == entity.WithdrawalStatusCancelled {
		logger.Info().
			Str("withdrawal_id", withdrawal.ID.String()).
			Str("status", string(withdrawal.Status)).
			Msg("Withdrawal already terminal, ignoring payout webhook")
		return nil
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

	withdrawalRepoTx := uc.withdrawalRepo.WithTX(tx)
	walletRepoTx := uc.walletRepo.WithTX(tx)

	// 3. Relecture sous TX avec VERROUILLAGE PESSIMISTE
	withdrawal, err = withdrawalRepoTx.FindByProviderRefForUpdate(ctx, providerRef)
	if err != nil {
		return fmt.Errorf("withdrawal not found in tx: %w", err)
	}

	if withdrawal.Status == entity.WithdrawalStatusSuccess ||
		withdrawal.Status == entity.WithdrawalStatusFailed ||
		withdrawal.Status == entity.WithdrawalStatusCancelled {
		logger.Info().
			Str("withdrawal_id", withdrawal.ID.String()).
			Msg("Withdrawal became terminal concurrently, skipping")
		return nil
	}

	switch eventType {
	case "payout.success":
		operatorTxID := extractOperatorTransID(yengaPayload)
		if err := withdrawal.MarkSuccess(
			withdrawal.FeesCents,
			withdrawal.NetAmountCents,
			operatorTxID,
		); err != nil {
			return fmt.Errorf("failed to mark withdrawal as success: %w", err)
		}
		if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
			return fmt.Errorf("failed to update withdrawal status: %w", err)
		}
		logger.Info().
			Str("withdrawal_id", withdrawal.ID.String()).
			Str("operator_transaction_id", operatorTxID).
			Msg("Withdrawal marked as SUCCESS")

	case "payout.failed":
		if err := uc.handlePayoutFailed(ctx, logger, withdrawal, yengaPayload, withdrawalRepoTx, walletRepoTx, tx); err != nil {
			return err
		}

	default:
		logger.Warn().Str("event_type", eventType).Msg("Unknown payout event type, ignoring")
		return nil
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

func (uc *ProcessPayoutWebhookUsecase) handlePayoutFailed(
	ctx context.Context,
	logger *zerolog.Logger,
	withdrawal *entity.Withdrawal,
	yengaPayload map[string]interface{},
	withdrawalRepoTx repository.WithdrawalRepository,
	walletRepoTx repository.MerchantWalletRepository,
	tx repository.Tx,
) error {
	// Fail-closed : le ledger est obligatoire
	if uc.txnRepo == nil {
		return fmt.Errorf("txnRepo is required for payout reverse — cannot proceed without ledger")
	}

	reason := extractErrorMessage(yengaPayload)
	withdrawalID := withdrawal.ID.String()
	shopID := withdrawal.ShopID.String()
	refundAmount := withdrawal.AmountCents

	if refundAmount <= 0 {
		return fmt.Errorf("invalid withdrawal amount_cents for refund: %d", refundAmount)
	}

	// Idempotence ledger : reverse déjà posé
	refType := "withdrawal_reversal"
	existing, findErr := uc.txnRepo.WithTX(tx).FindByReferenceID(ctx, refType, withdrawalID)

	// Fail-closed sur toute erreur autre que "not found"
	if findErr != nil && !errors.Is(findErr, repository.ErrWalletTransactionNotFound) {
		return fmt.Errorf("failed to check existing withdrawal_reversal: %w", findErr)
	}

	if existing != nil && existing.Status == entity.WalletTxCompleted {
		logger.Info().
			Str("withdrawal_id", withdrawalID).
			Str("existing_txn", existing.ID).
			Msg("Ledger withdrawal_reversal already present — skip balance refund")

		if err := withdrawal.MarkFailed(reason); err != nil {
			logger.Warn().Err(err).Msg("MarkFailed after existing reversal")
		} else if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
			return fmt.Errorf("failed to update withdrawal status: %w", err)
		}
		return nil
	}

	if err := withdrawal.MarkFailed(reason); err != nil {
		return fmt.Errorf("failed to mark withdrawal as failed: %w", err)
	}
	if err := withdrawalRepoTx.Update(ctx, withdrawal); err != nil {
		return fmt.Errorf("failed to update withdrawal status: %w", err)
	}

	wallet, err := walletRepoTx.FindByShopIDForUpdate(ctx, shopID)
	if err != nil {
		return fmt.Errorf("failed to find wallet for refund: %w", err)
	}

	wallet.BalanceCents += refundAmount
	wallet.UpdatedAt = time.Now().UTC()

	if err := walletRepoTx.Update(ctx, wallet); err != nil {
		return fmt.Errorf("failed to refund wallet: %w", err)
	}

	refID := withdrawalID
	desc := fmt.Sprintf("Payout webhook reverse for withdrawal %s (%s)", withdrawalID, reason)
	txn := &entity.WalletTransaction{
		ID:                uuid.New().String(),
		ShopID:            shopID,
		TransactionType:   entity.WalletTxDeposit,
		AmountCents:       refundAmount,
		BalanceAfterCents: wallet.BalanceCents,
		ReferenceType:     &refType,
		ReferenceID:       &refID,
		Description:       &desc,
		Status:            entity.WalletTxCompleted,
	}

	if err := uc.txnRepo.WithTX(tx).Create(ctx, txn); err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "duplicate key") ||
			strings.Contains(msg, "unique constraint") ||
			strings.Contains(msg, "23505") {

			// Relecture pour vérifier que la transaction gagnante est correcte
			existing, reErr := uc.txnRepo.WithTX(tx).FindByReferenceID(ctx, refType, withdrawalID)
			if reErr != nil {
				return fmt.Errorf("unique conflict but failed to re-read reversal: %w", reErr)
			}
			if existing == nil || existing.Status != entity.WalletTxCompleted || existing.AmountCents != refundAmount {
				return fmt.Errorf("unique conflict with mismatched reversal transaction")
			}
			logger.Info().Msg("Ledger withdrawal_reversal unique hit — verified as idempotent success")
		} else {
			return fmt.Errorf("failed to create withdrawal_reversal ledger: %w", err)
		}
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

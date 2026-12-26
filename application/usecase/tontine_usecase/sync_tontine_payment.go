package tontineusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/rs/zerolog"
)

// SyncTontinePaymentUsecase permet de synchroniser manuellement ou via cron le statut d'un paiement tontine
type SyncTontinePaymentUsecase struct {
	paymentRepo      repository.TontinePaymentRepository
	groupRepo        repository.TontineGroupRepository
	paymentRegistry  paymentusecase.PaymentRegistry
	tontineWebhookUC *paymentusecase.ProcessTontineWebhookUsecase
	txManager        repository.TxManager // 🛡 v4.11.0 : Pour FOR UPDATE
	uow              repository.UnitOfWork
}

// NewSyncTontinePaymentUsecase crée une nouvelle instance
func NewSyncTontinePaymentUsecase(
	paymentRepo repository.TontinePaymentRepository,
	groupRepo repository.TontineGroupRepository,
	paymentRegistry paymentusecase.PaymentRegistry,
	tontineWebhookUC *paymentusecase.ProcessTontineWebhookUsecase,
	txManager repository.TxManager, // 🛡 v4.11.0 : Ajouté
) *SyncTontinePaymentUsecase {
	return &SyncTontinePaymentUsecase{
		paymentRepo:      paymentRepo,
		groupRepo:        groupRepo,
		paymentRegistry:  paymentRegistry,
		tontineWebhookUC: tontineWebhookUC,
		txManager:        txManager,
	}
}

// WithUnitOfWork configure l'UnitOfWork pour l'exécution transactionnelle via contexte.
func (uc *SyncTontinePaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *SyncTontinePaymentUsecase {
	uc.uow = uow
	return uc
}

type SyncPaymentRequest struct {
	PaymentID      string `json:"payment_id"`
	CustomerID     string `json:"customer_id"`
	ProviderIntent string `json:"provider_intent,omitempty"`
}

type SyncPaymentResponse struct {
	PaymentID     string `json:"payment_id"`
	CurrentStatus string `json:"current_status"`
	Synced        bool   `json:"synced"`
	Message       string `json:"message"`
}

// Execute synchronise le statut d'un paiement tontine avec protection anti-race condition
func (uc *SyncTontinePaymentUsecase) Execute(ctx context.Context, req *SyncPaymentRequest) (*SyncPaymentResponse, error) {
	logger := zerolog.Ctx(ctx)

	var payment *entity.TontinePayment
	var earlyResp *SyncPaymentResponse

	lockAndCheck := func(txCtx context.Context, paymentRepoTx repository.TontinePaymentRepository) error {
		// Verrou pessimiste : FOR UPDATE bloque les autres syncs simultanés
		p, err := paymentRepoTx.FindByIDUnscopedForUpdate(txCtx, req.PaymentID)
		if err != nil {
			return fmt.Errorf("payment not found: %w", err)
		}

		if p.CustomerID != req.CustomerID {
			return fmt.Errorf("payment does not belong to this customer")
		}

		payment = p

		// Double-check après acquisition du verrou (idempotence)
		if p.IsDone() {
			earlyResp = &SyncPaymentResponse{
				PaymentID:     p.ID,
				CurrentStatus: p.Status,
				Synced:        false,
				Message:       "Payment already completed",
			}
		}
		return nil
	}

	// ============================================================
	// 🛡 v4.11.0 : ANTI-RACE CONDITION
	// Démarrer une transaction et verrouiller le paiement avec FOR UPDATE
	// pour éviter les doubles syncs simultanés (cron + manuel)
	// ============================================================
	if uc.uow != nil {
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			return lockAndCheck(txCtx, uc.paymentRepo)
		}); err != nil {
			return nil, err
		}
	} else {
		tx, err := uc.txManager.BeginTx(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to start transaction: %w", err)
		}

		// 🛡 ROLLBACK ROBUSTE : Ignore l'erreur normale sql.ErrTxDone si le Commit a déjà réussi
		defer func() {
			if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
				logger.Error().Err(err).Msg("unexpected error during transaction rollback")
			}
		}()

		paymentRepoTx := uc.paymentRepo.WithTX(tx)
		if err := lockAndCheck(ctx, paymentRepoTx); err != nil {
			return nil, err
		}
		if earlyResp != nil {
			return earlyResp, nil
		}

		// Commit le verrou AVANT d'appeler le provider externe (évite deadlock)
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit transaction: %w", err)
		}
	}

	if earlyResp != nil {
		return earlyResp, nil
	}

	intentID := strings.TrimSpace(payment.ProviderIntentID)
	if reqIntent := strings.TrimSpace(req.ProviderIntent); reqIntent != "" && reqIntent != intentID {
		return nil, fmt.Errorf("provider_intent does not match payment")
	}

	if intentID == "" {
		return nil, fmt.Errorf("no provider intent ID available for sync. The payment may have been initiated via a flow that does not support programmatic status checking, or the intent ID was not saved")
	}

	provider, err := uc.paymentRegistry.GetAvailable(ctx, entity.ProviderYengaPay)
	if err != nil {
		return nil, fmt.Errorf("payment provider not available: %w", err)
	}

	logger.Info().Str("intent_id", intentID).Msg("Checking payment status with YengaPay")
	statusResp, err := provider.CheckStatus(ctx, intentID)
	if err != nil {
		logger.Warn().Err(err).Str("intent_id", intentID).Msg("Failed to check status with provider")
		return &SyncPaymentResponse{
			PaymentID:     payment.ID,
			CurrentStatus: payment.Status,
			Synced:        false,
			Message:       "Failed to check status with provider: " + err.Error(),
		}, nil
	}

	// Si le statut est SUCCESS, déclencher la logique de webhook
	if statusResp.Status == entity.PaymentStatusSuccess && !payment.IsDone() {
		logger.Info().Str("payment_id", payment.ID).Msg("Payment is SUCCESS on provider, triggering webhook logic")

		if payment.YengaPayReference == nil || strings.TrimSpace(*payment.YengaPayReference) == "" {
			return nil, fmt.Errorf("payment has no provider reference")
		}
		ref := *payment.YengaPayReference
		externalID := statusResp.ProviderRef
		if externalID == "" {
			externalID = intentID
		}

		// ProcessTontineWebhookUsecase gère ses propres verrous (idempotent)
		err = uc.tontineWebhookUC.Execute(ctx, ref, externalID, entity.PaymentStatusSuccess)
		if err != nil {
			logger.Error().Err(err).Msg("Failed to process tontine webhook logic during sync")
			return &SyncPaymentResponse{
				PaymentID:     payment.ID,
				CurrentStatus: payment.Status,
				Synced:        false,
				Message:       "Failed to process completion logic: " + err.Error(),
			}, nil
		}

		updatedPayment, err := uc.paymentRepo.FindByIDUnscoped(ctx, req.PaymentID)
		if err == nil {
			payment = updatedPayment
		}

		return &SyncPaymentResponse{
			PaymentID:     payment.ID,
			CurrentStatus: payment.Status,
			Synced:        true,
			Message:       "Payment successfully synced and completed",
		}, nil
	}

	if statusResp.Status == entity.PaymentStatusFailed && payment.Status != string(entity.TontinePaymentFailed) {
		logger.Info().Str("payment_id", payment.ID).Msg("Payment is FAILED on provider, updating status")
		var failResp *SyncPaymentResponse

		markFailed := func(txCtx context.Context, paymentRepoTx repository.TontinePaymentRepository) error {
			fresh, lockErr := paymentRepoTx.FindByIDUnscopedForUpdate(txCtx, payment.ID)
			if lockErr != nil {
				return fmt.Errorf("failed to lock payment for failure update: %w", lockErr)
			}
			if fresh.IsDone() {
				failResp = &SyncPaymentResponse{
					PaymentID:     fresh.ID,
					CurrentStatus: fresh.Status,
					Synced:        false,
					Message:       "Payment already completed",
				}
				return nil
			}

			if err := paymentRepoTx.UpdateStatus(txCtx, fresh.ID, string(entity.TontinePaymentFailed)); err != nil {
				return fmt.Errorf("failed to update payment status to failed: %w", err)
			}

			failResp = &SyncPaymentResponse{
				PaymentID:     fresh.ID,
				CurrentStatus: string(entity.TontinePaymentFailed),
				Synced:        true,
				Message:       "Payment marked as failed based on provider status",
			}
			return nil
		}

		if uc.uow != nil {
			if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
				return markFailed(txCtx, uc.paymentRepo)
			}); err != nil {
				return nil, err
			}
			return failResp, nil
		}

		txFail, txErr := uc.txManager.BeginTx(ctx)
		if txErr != nil {
			return nil, fmt.Errorf("failed to start transaction: %w", txErr)
		}
		defer func() {
			if rbErr := txFail.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
				logger.Error().Err(rbErr).Msg("unexpected error during txFail rollback")
			}
		}()

		if err := markFailed(ctx, uc.paymentRepo.WithTX(txFail)); err != nil {
			return nil, err
		}
		if !failResp.Synced {
			return failResp, nil
		}
		if err := txFail.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit failed status update: %w", err)
		}
		return failResp, nil
	}

	return &SyncPaymentResponse{
		PaymentID:     payment.ID,
		CurrentStatus: payment.Status,
		Synced:        false,
		Message:       fmt.Sprintf("Payment status is still %s on provider", statusResp.Status),
	}, nil
}

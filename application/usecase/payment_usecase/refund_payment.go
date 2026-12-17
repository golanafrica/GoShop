package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// RefundPaymentUsecase gère les remboursements
type RefundPaymentUsecase struct {
	paymentRepo repository.PaymentRepository
	registry    PaymentRegistry
	txManager   repository.TxManager
}

// NewRefundPaymentUsecase crée une nouvelle instance
func NewRefundPaymentUsecase(
	paymentRepo repository.PaymentRepository,
	registry PaymentRegistry,
	txManager repository.TxManager,
) *RefundPaymentUsecase {
	return &RefundPaymentUsecase{
		paymentRepo: paymentRepo,
		registry:    registry,
		txManager:   txManager,
	}
}

// Execute effectue le remboursement
func (uc *RefundPaymentUsecase) Execute(ctx context.Context, req *paymentdto.RefundPaymentRequest) (*paymentdto.PaymentResponse, error) {
	logger := zerolog.Ctx(ctx)

	// 1. Vérifier le shop (multi-tenant)
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	// 2. Valider la requête
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("invalid request: %w", err)
	}

	// 3. Récupérer le paiement
	paymentID, err := uuid.Parse(req.PaymentID)
	if err != nil {
		return nil, fmt.Errorf("invalid payment_id: %w", err)
	}

	paymentEntity, err := uc.paymentRepo.FindByID(ctx, paymentID)
	if err != nil {
		return nil, fmt.Errorf("payment not found: %w", err)
	}

	// 4. Vérifier que le paiement appartient au shop courant
	if paymentEntity.ShopID != shop.ID {
		return nil, fmt.Errorf("payment does not belong to current shop")
	}

	// 5. Vérifier que le paiement est remboursable
	if paymentEntity.Status == entity.PaymentStatusRefunded {
		return nil, fmt.Errorf("payment has already been fully refunded")
	}
	if paymentEntity.Status != entity.PaymentStatusSuccess && paymentEntity.Status != entity.PaymentStatusPartiallyRefunded {
		return nil, fmt.Errorf("only successful or partially refunded payments can be refunded (current status: %s)", paymentEntity.Status)
	}

	// Calculer le montant restant remboursable
	alreadyRefunded := paymentEntity.RefundedAmountCents
	remainingRefundable := paymentEntity.AmountCents - alreadyRefunded

	if remainingRefundable <= 0 {
		return nil, fmt.Errorf("payment has already been fully refunded")
	}

	// 6. Déterminer le montant du remboursement
	refundAmount := req.AmountCents
	if refundAmount == 0 {
		refundAmount = remainingRefundable
	}

	if refundAmount > remainingRefundable {
		return nil, fmt.Errorf("refund amount (%d) exceeds remaining refundable amount (%d)", refundAmount, remainingRefundable)
	}

	logger.Info().
		Str("payment_id", paymentID.String()).
		Int64("refund_amount", refundAmount).
		Int64("remaining_refundable", remainingRefundable).
		Str("reason", req.Reason).
		Msg("Initiating refund")

	// 7. Vérification d'idempotence
	idemKey := req.IdempotencyKey

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	txPaymentRepo := uc.paymentRepo.WithTX(tx)

	existing, err := txPaymentRepo.FindPaymentRefundByIdempotency(ctx, shop.ID, idemKey)
	if err != nil {
		return nil, fmt.Errorf("lookup refund idempotency: %w", err)
	}
	if existing != nil {
		if existing.PaymentID != paymentID {
			return nil, fmt.Errorf("idempotency conflict: key %s is associated with payment %s, not %s", idemKey, existing.PaymentID, paymentID)
		}
		if existing.AmountCents != refundAmount {
			return nil, fmt.Errorf("idempotency conflict: key %s exists with amount %d, requested %d", idemKey, existing.AmountCents, refundAmount)
		}

		switch existing.Status {
		case entity.PaymentRefundCompleted:
			p, err := uc.paymentRepo.FindByID(ctx, paymentID)
			if err != nil {
				return nil, err
			}
			return mapPaymentToResponse(p), nil
		case entity.PaymentRefundPending, entity.PaymentRefundReconciliationRequired:
			return nil, fmt.Errorf("refund already in progress or awaiting reconciliation (key=%s)", idemKey)
		case entity.PaymentRefundFailed:
			return nil, fmt.Errorf("refund previously failed for this idempotency key — use a new key")
		}
	}

	refundRow := &entity.PaymentRefund{
		ID:             uuid.New(),
		PaymentID:      paymentID,
		ShopID:         shop.ID,
		AmountCents:    refundAmount,
		Status:         entity.PaymentRefundPending,
		Reason:         req.Reason,
		IdempotencyKey: idemKey,
		ProviderRef:    paymentEntity.ProviderRef,
	}

	if err := txPaymentRepo.CreatePaymentRefund(ctx, refundRow); err != nil {
		// 🆕 PR-2 Bis FIX : Gérer la race condition sur la contrainte unique d'idempotence
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "23505") {
			existing, checkErr := uc.paymentRepo.FindPaymentRefundByIdempotency(ctx, shop.ID, idemKey)
			if checkErr != nil {
				return nil, fmt.Errorf("failed to re-check idempotency after unique violation: %w", checkErr)
			}
			if existing != nil {
				// 🆕 PR-2 Bis FIX : Vérification STRICTE
				if existing.PaymentID != paymentID {
					return nil, fmt.Errorf("idempotency conflict: key %s belongs to payment %s, not %s", idemKey, existing.PaymentID, paymentID)
				}
				if existing.AmountCents != refundAmount {
					return nil, fmt.Errorf("idempotency conflict: key %s exists with amount %d, requested %d", idemKey, existing.AmountCents, refundAmount)
				}
				switch existing.Status {
				case entity.PaymentRefundCompleted:
					p, err := uc.paymentRepo.FindByID(ctx, paymentID)
					if err != nil {
						return nil, err
					}
					return mapPaymentToResponse(p), nil
				case entity.PaymentRefundPending, entity.PaymentRefundReconciliationRequired:
					return nil, fmt.Errorf("refund already in progress or awaiting reconciliation (key=%s)", idemKey)
				case entity.PaymentRefundFailed:
					return nil, fmt.Errorf("refund previously failed for this idempotency key — use a new key")
				}
			}
		}
		return nil, fmt.Errorf("create payment refund: %w", err)
	}

	// 8. Déterminer le nouveau statut (utilisé uniquement pour l'appel ; le SQL le recalcule)
	var reservedStatus entity.PaymentStatus
	if refundAmount == remainingRefundable {
		reservedStatus = entity.PaymentStatusRefunded
	} else {
		reservedStatus = entity.PaymentStatusPartiallyRefunded
	}

	// 9. RÉSERVATION ATOMIQUE
	ok, err := txPaymentRepo.AddRefundAmount(ctx, paymentID, refundAmount, reservedStatus)
	if err != nil {
		return nil, fmt.Errorf("reserve refund amount: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("refund amount (%d) exceeds remaining refundable amount (concurrent or insufficient)", refundAmount)
	}

	// Commit de la transaction de réservation
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit refund reservation: %w", err)
	}

	// 10. Appel provider
	requiresProviderCall := paymentRequiresProviderRefund(paymentEntity.Provider)
	if requiresProviderCall {
		if paymentEntity.ProviderRef == nil || *paymentEntity.ProviderRef == "" {
			cause := fmt.Errorf("cannot refund: missing provider reference for provider %s", paymentEntity.Provider)
			if reverseErr := uc.reverseRejectedRefund(ctx, refundRow, "missing provider_ref"); reverseErr != nil {
				return nil, errors.Join(cause, reverseErr)
			}
			return nil, cause
		}

		provider, err := uc.registry.Get(paymentEntity.Provider)
		if err != nil {
			cause := fmt.Errorf("provider not found: %w", err)
			if reverseErr := uc.reverseRejectedRefund(ctx, refundRow, err.Error()); reverseErr != nil {
				return nil, errors.Join(cause, reverseErr)
			}
			return nil, cause
		}

		customerPhone := ""
		if paymentEntity.CustomerPhone != nil {
			customerPhone = *paymentEntity.CustomerPhone
		}
		operator := ""
		if paymentEntity.Metadata != nil {
			if op, ok := paymentEntity.Metadata["operator"].(string); ok {
				operator = op
			}
		}

		if err := provider.Refund(ctx, *paymentEntity.ProviderRef, refundAmount, customerPhone, operator); err != nil {
			var errDefinitive *payment.ErrRefundDefinitive
			var errUncertain *payment.ErrRefundUncertain

			if errors.As(err, &errDefinitive) {
				logger.Warn().Err(err).Msg("Refund definitively rejected by provider, reversing local reservation")
				cause := fmt.Errorf("refund rejected by provider: %w", err)
				if reverseErr := uc.reverseRejectedRefund(ctx, refundRow, errDefinitive.Message); reverseErr != nil {
					return nil, errors.Join(cause, reverseErr)
				}
				return nil, cause
			}

			if errors.As(err, &errUncertain) {
				logger.Error().Err(err).
					Str("payment_id", paymentID.String()).
					Int64("amount", refundAmount).
					Str("provider_ref", *paymentEntity.ProviderRef).
					Msg("CRITICAL: provider refund outcome UNKNOWN — reservation kept")
				if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, errUncertain.Error()); stErr != nil {
					logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required")
				}
				return nil, fmt.Errorf("refund outcome uncertain, flagged for reconciliation: %w", err)
			}

			logger.Error().Err(err).
				Str("payment_id", paymentID.String()).
				Int64("amount", refundAmount).
				Str("provider_ref", *paymentEntity.ProviderRef).
				Msg("CRITICAL: provider refund failed with unknown error — reservation kept for reconciliation")
			if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, err.Error()); stErr != nil {
				logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required after unknown error")
			}
			return nil, fmt.Errorf("refund outcome unknown, flagged for reconciliation: %w", err)
		}
	}

	// 11. Provider succeeded. Re-read and update metadata.
	paymentEntity, err = uc.paymentRepo.FindByID(ctx, paymentID)
	if err != nil {
		logger.Error().Err(err).Msg("refund reserved and provider OK but reload failed")
		if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, err.Error()); stErr != nil {
			logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required after reload failure")
		}
		return nil, fmt.Errorf("reload payment after refund: %w", err)
	}

	if paymentEntity.Metadata == nil {
		paymentEntity.Metadata = make(map[string]interface{})
	}
	paymentEntity.Metadata["last_refund_reason"] = req.Reason
	paymentEntity.Metadata["last_refund_amount"] = refundAmount
	paymentEntity.Metadata["total_refunded_amount"] = paymentEntity.RefundedAmountCents

	// 🆕 P0-05 FIX : On utilise UpdatePaymentMetadata pour éviter d'écraser refunded_amount_cents
	// avec une valeur obsolète lue lors du FindByID ci-dessus en cas de concurrence.
	if err := uc.paymentRepo.UpdatePaymentMetadata(ctx, paymentID, paymentEntity.Metadata); err != nil {
		logger.Error().Err(err).Msg("CRITICAL: refund OK at provider but metadata update failed")
		if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, err.Error()); stErr != nil {
			logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required after metadata update fail")
		}
		return nil, fmt.Errorf("update payment metadata after refund: %w", err)
	}

	// 12. Finalisation
	if err := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundCompleted, ""); err != nil {
		logger.Error().Err(err).
			Str("payment_id", paymentID.String()).
			Str("refund_id", refundRow.ID.String()).
			Msg("CRITICAL: provider/refund cumul OK but payment_refunds status not completed — reconcile manually")
		return nil, fmt.Errorf("refund applied but failed to finalize payment_refunds row: %w", err)
	}

	logger.Info().
		Str("payment_id", paymentID.String()).
		Int64("refund_amount", refundAmount).
		Str("new_status", string(paymentEntity.Status)).
		Msg("Refund completed successfully (atomic reservation)")

	return mapPaymentToResponse(paymentEntity), nil
}

// reverseRejectedRefund may only be called when no cash-out was submitted or
// the provider definitively rejected it. Never call it for uncertain outcomes.
func (uc *RefundPaymentUsecase) reverseRejectedRefund(ctx context.Context, refund *entity.PaymentRefund, reason string) error {
	if err := uc.reverseRejectedRefundTx(ctx, refund, reason); err != nil {
		zerolog.Ctx(ctx).Error().Err(err).
			Str("refund_id", refund.ID.String()).
			Str("payment_id", refund.PaymentID.String()).
			Msg("CRITICAL: refund compensation unresolved; manual reconciliation required")

		// The compensation transaction has exited. The repository's terminal
		// status guard prevents overwriting a committed/terminal refund if a
		// commit outcome was ambiguous or another operation resolved it.
		cause := fmt.Errorf("refund reversal unresolved — manual reconciliation required: %w", err)
		if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refund.ID, entity.PaymentRefundReconciliationRequired, cause.Error()); stErr != nil {
			zerolog.Ctx(ctx).Error().Err(stErr).Str("refund_id", refund.ID.String()).
				Msg("CRITICAL: failed to persist refund reconciliation requirement")
			return errors.Join(cause, fmt.Errorf("failed to flag refund for reconciliation: %w", stErr))
		}
		return cause
	}
	return nil
}

func (uc *RefundPaymentUsecase) reverseRejectedRefundTx(ctx context.Context, refund *entity.PaymentRefund, reason string) (err error) {
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund reversal transaction: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback refund reversal transaction: %w", rbErr))
		}
	}()

	txRepo := uc.paymentRepo.WithTX(tx)
	// Claim the individual refund row via its guarded status transition before
	// subtracting the reservation. A terminal row cannot be reversed twice.
	// Both operations roll back together if either fails.
	if err := txRepo.UpdatePaymentRefundStatus(ctx, refund.ID, entity.PaymentRefundFailed, reason); err != nil {
		return fmt.Errorf("claim refund failure for reversal: %w", err)
	}
	ok, err := txRepo.ReverseRefundAmountAndRecompute(ctx, refund.PaymentID, refund.AmountCents)
	if err != nil {
		return fmt.Errorf("reverse refund reservation: %w", err)
	}
	if !ok {
		return fmt.Errorf("reverse refund reservation affected no row")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund reversal: %w", err)
	}
	return nil
}

func paymentRequiresProviderRefund(p entity.PaymentProvider) bool {
	switch p {
	case entity.ProviderYengaPay, entity.ProviderOrangeMoney, entity.ProviderMoovMoney, entity.ProviderWave:
		return true
	default:
		return false
	}
}

package paymentusecase

import (
	"context"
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

	// 7. 🛡️ PR-6 FIX : Vérification d'idempotence (la clé est désormais obligatoire au niveau du DTO)
	idemKey := req.IdempotencyKey

	// ✅ CORRECTION P0-05 : Début de transaction pour l'atomicité de la réservation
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
		// ✅ CORRECTION P0-04 : Vérification stricte de tous les paramètres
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
		// 🆕 PR-2 FIX : Gérer la race condition sur la contrainte unique d'idempotence.
		// En cas de violation (23505), la transaction PostgreSQL est "aborted".
		// Toute requête sur cette transaction échouera. Il faut donc relire via le repo de base.
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "23505") {

			// Lecture HORS de la transaction avortée (uc.paymentRepo au lieu de txPaymentRepo)
			existing, checkErr := uc.paymentRepo.FindPaymentRefundByIdempotency(ctx, shop.ID, idemKey)
			if checkErr != nil {
				return nil, fmt.Errorf("failed to re-check idempotency after unique violation: %w", checkErr)
			}
			if existing != nil {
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

	// 8. Déterminer le nouveau statut après ce refund
	var reservedStatus entity.PaymentStatus
	if refundAmount == remainingRefundable {
		reservedStatus = entity.PaymentStatusRefunded
	} else {
		reservedStatus = entity.PaymentStatusPartiallyRefunded
	}

	// 9. RÉSERVATION ATOMIQUE AVANT l'appel provider (anti-course)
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

	// 10. Appel provider (HORS de la transaction de réservation, car cela peut prendre du temps)
	requiresProviderCall := paymentRequiresProviderRefund(paymentEntity.Provider)
	if requiresProviderCall {
		if paymentEntity.ProviderRef == nil || *paymentEntity.ProviderRef == "" {
			// Rollback logique de la réservation car on ne peut pas appeler le provider
			if _, revErr := uc.paymentRepo.ReverseRefundAmountAndRecompute(ctx, paymentID, refundAmount); revErr != nil {
				logger.Error().Err(revErr).
					Str("payment_id", paymentID.String()).
					Msg("CRITICAL: missing provider_ref and reverse reservation failed")
				if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, revErr.Error()); stErr != nil {
					logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required")
				}
			} else if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundFailed, "missing provider_ref"); stErr != nil {
				logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund failed after missing provider_ref")
			}
			return nil, fmt.Errorf("cannot refund: missing provider reference for provider %s — manual reconciliation required", paymentEntity.Provider)
		}

		provider, err := uc.registry.Get(paymentEntity.Provider)
		if err != nil {
			if _, revErr := uc.paymentRepo.ReverseRefundAmountAndRecompute(ctx, paymentID, refundAmount); revErr != nil {
				logger.Error().Err(revErr).Msg("CRITICAL: failed to reverse refund reservation after provider not found")
				if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, revErr.Error()); stErr != nil {
					logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required")
				}
			} else if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundFailed, err.Error()); stErr != nil {
				logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund failed after provider not found")
			}
			return nil, fmt.Errorf("provider not found: %w", err)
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

		// 🛡️ PR-E FIX : Appel au provider avec gestion typée des erreurs
		if err := provider.Refund(ctx, *paymentEntity.ProviderRef, refundAmount, customerPhone, operator); err != nil {
			var errDefinitive *payment.ErrRefundDefinitive
			var errUncertain *payment.ErrRefundUncertain

			if errors.As(err, &errDefinitive) {
				// Échec confirmé : on annule la réservation locale immédiatement
				logger.Warn().Err(err).Msg("Refund definitively rejected by provider, reversing local reservation")
				if _, revErr := uc.paymentRepo.ReverseRefundAmountAndRecompute(ctx, paymentID, refundAmount); revErr != nil {
					logger.Error().Err(revErr).
						Str("payment_id", paymentID.String()).
						Int64("amount", refundAmount).
						Msg("CRITICAL: definitive provider reject AND reverse failed — manual reconciliation required")
					if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, revErr.Error()); stErr != nil {
						logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required after reverse failure")
					}
					return nil, fmt.Errorf("refund rejected by provider and reverse failed: %w", err)
				}
				if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundFailed, errDefinitive.Message); stErr != nil {
					logger.Error().Err(stErr).Msg("CRITICAL: reverse OK but failed to mark payment_refund failed")
				}
				return nil, fmt.Errorf("refund rejected by provider: %w", err)
			}

			if errors.As(err, &errUncertain) {
				// Résultat incertain : ON NE TOUCHE PAS À LA RÉSERVATION LOCALE.
				// On marque comme nécessitant une réconciliation manuelle ou via API de vérification.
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

			// 🛡️ PR-E FIX : Pour les erreurs inconnues, on garde la réservation par sécurité
			// et on exige une réconciliation (pas PaymentRefundFailed qui impliquerait un rollback).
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

	// 11. Provider succeeded. Now we MUST update our DB.
	// Re-read payment to get latest state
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

	if err := uc.paymentRepo.Update(ctx, paymentEntity); err != nil {
		logger.Error().Err(err).Msg("CRITICAL: refund OK at provider but metadata update failed")
		if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refundRow.ID, entity.PaymentRefundReconciliationRequired, err.Error()); stErr != nil {
			logger.Error().Err(stErr).Msg("CRITICAL: failed to mark payment_refund reconciliation_required after metadata update fail")
		}
		return nil, fmt.Errorf("update payment metadata after refund: %w", err)
	}

	// 12. 🛡️ A03 FIX : Finalisation ligne payment_refunds — ne pas ignorer l'erreur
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

func paymentRequiresProviderRefund(p entity.PaymentProvider) bool {
	switch p {
	case entity.ProviderYengaPay, entity.ProviderOrangeMoney, entity.ProviderMoovMoney, entity.ProviderWave:
		return true
	default:
		return false
	}
}

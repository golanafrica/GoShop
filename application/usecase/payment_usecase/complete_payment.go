package paymentusecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type CompletePaymentUsecase struct {
	paymentRepo          repository.PaymentRepository
	orderRepo            repository.OrderRepository
	registry             PaymentRegistry
	shopSettingsRepo     ShopPaymentSettingsRepository
	escrowRepo           repository.EscrowAccountRepository
	uow                  repository.UnitOfWork
	installmentProcessor InstallmentPaymentProcessor
}

func NewCompletePaymentUsecase(
	paymentRepo repository.PaymentRepository,
	orderRepo repository.OrderRepository,
	registry PaymentRegistry,
	shopSettingsRepo ShopPaymentSettingsRepository,
	escrowRepo repository.EscrowAccountRepository,
) *CompletePaymentUsecase {
	return &CompletePaymentUsecase{
		paymentRepo:      paymentRepo,
		orderRepo:        orderRepo,
		registry:         registry,
		shopSettingsRepo: shopSettingsRepo,
		escrowRepo:       escrowRepo,
	}
}

// WithUnitOfWork injecte le UnitOfWork pour rendre la finalisation atomique (optionnel).
func (uc *CompletePaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *CompletePaymentUsecase {
	uc.uow = uow
	return uc
}

// WithInstallmentProcessor injecte le processeur de paiements échelonnés (optionnel).
func (uc *CompletePaymentUsecase) WithInstallmentProcessor(p InstallmentPaymentProcessor) *CompletePaymentUsecase {
	uc.installmentProcessor = p
	return uc
}

func (uc *CompletePaymentUsecase) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if uc.uow == nil {
		return fn(ctx)
	}
	return uc.uow.WithinTx(ctx, fn)
}

func (uc *CompletePaymentUsecase) Execute(ctx context.Context, req *paymentdto.CompletePaymentRequest) (*paymentdto.PaymentResponse, error) {
	logger := zerolog.Ctx(ctx)

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	logger.Info().
		Str("shop_id", shop.ID.String()).
		Str("payment_id", req.PaymentID).
		Msg("Completing payment with OTP")

	paymentUUID, err := uuid.Parse(req.PaymentID)
	if err != nil {
		return nil, fmt.Errorf("invalid payment_id format: %w", err)
	}

	paymentEntity, err := uc.paymentRepo.FindByID(ctx, paymentUUID)
	if err != nil {
		return nil, fmt.Errorf("payment not found: %w", err)
	}

	if paymentEntity.ShopID != shop.ID {
		return nil, fmt.Errorf("payment does not belong to current shop")
	}

	if paymentEntity.Status != entity.PaymentStatusProcessing {
		return nil, fmt.Errorf("payment is not in processing state (current: %s)", paymentEntity.Status)
	}

	provider, err := uc.registry.GetAvailable(ctx, paymentEntity.Provider)
	if err != nil {
		return nil, fmt.Errorf("provider not available: %w", err)
	}

	completable, ok := provider.(payment.ProviderCompletable)
	if !ok {
		return nil, fmt.Errorf("provider %s does not support payment completion", paymentEntity.Provider)
	}

	if paymentEntity.Metadata == nil {
		return nil, fmt.Errorf("payment has no metadata (operator info missing)")
	}

	operatorCode, _ := paymentEntity.Metadata["operator"].(string)
	if operatorCode == "" {
		return nil, fmt.Errorf("operator code not found in payment metadata")
	}

	customerPhone := ""
	if paymentEntity.CustomerPhone != nil {
		customerPhone = *paymentEntity.CustomerPhone
	}
	if customerPhone == "" {
		return nil, fmt.Errorf("customer phone not found")
	}

	providerRef := ""
	if paymentEntity.ProviderRef != nil {
		providerRef = *paymentEntity.ProviderRef
	}
	if providerRef == "" {
		return nil, fmt.Errorf("provider reference not found")
	}

	completeResp, err := completable.CompletePayment(ctx, providerRef, operatorCode, customerPhone, req.OTP)
	if err != nil {
		var initUnknown *payment.ErrPaymentInitUnknown
		if errors.As(err, &initUnknown) {
			logger.Error().Err(err).
				Str("payment_id", paymentEntity.ID.String()).
				Msg("CRITICAL: Payment completion outcome UNKNOWN. Leaving as PROCESSING for reconciliation.")
			if paymentEntity.Metadata == nil {
				paymentEntity.Metadata = make(map[string]interface{})
			}
			paymentEntity.Metadata["reconciliation_required"] = true
			paymentEntity.Metadata["last_complete_error"] = err.Error()
			if updateErr := uc.paymentRepo.Update(ctx, paymentEntity); updateErr != nil {
				logger.Error().Err(updateErr).Msg("Failed to update payment with reconciliation flag")
			}
			return nil, fmt.Errorf("payment completion outcome uncertain (reconciliation required): %w", err)
		}

		if markErr := paymentEntity.MarkFailed(err.Error()); markErr != nil {
			logger.Error().Err(markErr).Msg("Failed to mark payment as failed")
		}
		if updateErr := uc.paymentRepo.Update(ctx, paymentEntity); updateErr != nil {
			logger.Error().Err(updateErr).Msg("Failed to update payment")
		}
		return nil, fmt.Errorf("complete payment with provider: %w", err)
	}
	finalizedInTx := false
	if completeResp.Status == "DONE" {
		// 🛡 PR 4 AUDIT : Marquer le succès D'ABORD.
		if paymentEntity.AmountCents > 0 && (completeResp.Amount <= 0 || int64(completeResp.Amount)*100 != paymentEntity.AmountCents) {
			return nil, fmt.Errorf("payment amount mismatch: expected %d cents, got %d cents", paymentEntity.AmountCents, int64(completeResp.Amount)*100)
		}
		if paymentEntity.Metadata == nil {
			paymentEntity.Metadata = make(map[string]interface{})
		}
		if paymentEntity.ProviderRef != nil && *paymentEntity.ProviderRef != "" {
			paymentEntity.Metadata["provider_intent_id"] = *paymentEntity.ProviderRef
		}
		if completeResp.TransactionID != "" {
			paymentEntity.Metadata["provider_transaction_id"] = completeResp.TransactionID
		}
		successRef := "" // paymentEntity.ProviderRef
		if paymentEntity.ProviderRef != nil {
			successRef = *paymentEntity.ProviderRef
		}
		if successRef == "" {
			successRef = completeResp.TransactionID
		}
		if err := paymentEntity.MarkSuccess(successRef); err != nil {
			return nil, fmt.Errorf("mark payment as success: %w", err)
		}
		logger.Info().
			Str("payment_id", paymentEntity.ID.String()).
			Str("transaction_id", completeResp.TransactionID).
			Msg("Payment completed successfully")

		isInstallment := paymentEntity.ReferenceType != nil && *paymentEntity.ReferenceType == "installment"
		isCredit := paymentEntity.ReferenceType != nil && (*paymentEntity.ReferenceType == "credit_installment" || *paymentEntity.ReferenceType == "credit_down_payment")

		if isInstallment {
			paymentEntity.CommissionStatus = entity.CommissionStatusEscrowRetained
			delete(paymentEntity.Metadata, "escrow_pending")
			if err := uc.paymentRepo.Update(ctx, paymentEntity); err != nil {
				return nil, fmt.Errorf("update installment payment: %w", err)
			}
			finalizedInTx = true

			if uc.installmentProcessor != nil {
				trancheNum, ok := extractInstallmentTrancheNum(paymentEntity.Metadata)
				if !ok {
					return nil, fmt.Errorf("missing tranche_num in installment payment metadata (payment_id=%s)", paymentEntity.ID.String())
				}
				if err := uc.installmentProcessor.ProcessConfirmedInstallmentPayment(
					ctx,
					paymentEntity.ShopID.String(),
					paymentEntity.OrderID.String(),
					trancheNum,
					paymentEntity.ID.String(),
					successRef,
					paymentEntity.AmountCents,
				); err != nil {
					return nil, fmt.Errorf("process confirmed installment payment: %w", err)
				}
			}
		} else if paymentEntity.OrderID != uuid.Nil && !isCredit {
			escrowAlreadyCreated := false
			if paymentEntity.Metadata != nil {
				if created, ok := paymentEntity.Metadata["escrow_created"].(bool); ok && created {
					escrowAlreadyCreated = true
				}
			}

			// 🛡 PR4 : Gestion robuste de la confirmation de commande et de l'escrow
			if escrowAlreadyCreated {
				// Chemin de récupération : l'escrow existe déjà, on s'assure juste que la commande est confirmée
				logger.Info().Msg("Escrow already created — ensuring order confirmed only (recovery path)")
				if err := uc.ensureOrderConfirmed(ctx, paymentEntity, logger); err != nil {
					// On sauvegarde quand même le paiement comme succès avant de retourner l'erreur
					if updateErr := uc.paymentRepo.Update(ctx, paymentEntity); updateErr != nil {
						logger.Error().Err(updateErr).Msg("Failed to persist payment before order-confirm error")
					}
					return nil, fmt.Errorf("failed to confirm order on recovery: %w", err)
				}
			} else {
				commissionRate := 250
				if uc.shopSettingsRepo != nil {
					settings, err := uc.shopSettingsRepo.GetPaymentSettings(ctx, paymentEntity.ShopID)
					if err == nil && settings != nil {
						if settings.CashCommissionRate > 0 {
							commissionRate = settings.CashCommissionRate
						}
					}
				}

				commissionCents := (paymentEntity.AmountCents * int64(commissionRate)) / 10000
				providerFeesCents := completeResp.Fees * 100
				if providerFeesCents < 0 {
					providerFeesCents = 0
				}
				if providerFeesCents > paymentEntity.AmountCents {
					providerFeesCents = paymentEntity.AmountCents
				}
				paymentEntity.ProviderFeesCents = providerFeesCents
				netAmountCents := paymentEntity.AmountCents - providerFeesCents - commissionCents

				if netAmountCents > 0 && uc.escrowRepo != nil {
					now := time.Now().UTC()

					escrow := &entity.EscrowAccount{
						ShopID:              paymentEntity.ShopID,
						OrderID:             &paymentEntity.OrderID,
						SourceType:          entity.EscrowSourceOrder,
						TotalAmountCents:    paymentEntity.AmountCents - providerFeesCents,
						ReleasedAmountCents: 0,
						CommissionCents:     commissionCents,
						Status:              entity.EscrowAccountFundsHeld,
						FundsHeldAt:         now,
						CreatedAt:           now,
						UpdatedAt:           now,
					}

					if err := uc.runInTx(ctx, func(txCtx context.Context) error {
						if err := uc.escrowRepo.Create(txCtx, escrow); err != nil {
							return err
						}
						if paymentEntity.Metadata == nil {
							paymentEntity.Metadata = make(map[string]interface{})
						}
						paymentEntity.Metadata["escrow_created"] = true
						paymentEntity.CommissionStatus = entity.CommissionStatusEscrowRetained
						delete(paymentEntity.Metadata, "escrow_pending")
						if err := uc.ensureOrderConfirmed(txCtx, paymentEntity, logger); err != nil {
							return err
						}
						return uc.paymentRepo.Update(txCtx, paymentEntity)
					}); err != nil {
						logger.Error().Err(err).Msg("Failed atomic finalization (escrow/order/payment) in /complete")
						if paymentEntity.Metadata == nil {
							paymentEntity.Metadata = make(map[string]interface{})
						}
						delete(paymentEntity.Metadata, "escrow_created")
						paymentEntity.Metadata["escrow_pending"] = true
						if updateErr := uc.paymentRepo.Update(ctx, paymentEntity); updateErr != nil {
							logger.Error().Err(updateErr).Msg("Failed to persist payment after atomic finalization error")
						}
						return nil, fmt.Errorf("payment succeeded but finalization failed (flagged for reconciliation): %w", err)
					}
					finalizedInTx = true

					logger.Info().
						Int64("gross_amount", paymentEntity.AmountCents).
						Int64("provider_fees_cents", providerFeesCents).
						Int64("commission_cents", commissionCents).
						Int64("escrow_amount", netAmountCents).
						Str("escrow_id", escrow.ID.String()).
						Msg("✅ Funds successfully locked in Escrow via /complete")
				}
			}
		}
	} else {
		return nil, fmt.Errorf("unexpected status from provider: %s", completeResp.Status)
	}

	// Sauvegarde finale (si tout s'est bien passé ou si on est dans le chemin escrowAlreadyCreated)
	if !finalizedInTx {
		if err := uc.paymentRepo.Update(ctx, paymentEntity); err != nil {
			return nil, fmt.Errorf("update payment: %w", err)
		}
	}

	description := ""
	if paymentEntity.Description != nil {
		description = *paymentEntity.Description
	}

	return &paymentdto.PaymentResponse{
		ID:            paymentEntity.ID.String(),
		OrderID:       paymentEntity.OrderID.String(),
		Provider:      paymentEntity.Provider,
		ProviderRef:   providerRef,
		AmountCents:   paymentEntity.AmountCents,
		Currency:      paymentEntity.Currency,
		Status:        paymentEntity.Status,
		CustomerPhone: customerPhone,
		Description:   description,
		CreatedAt:     paymentEntity.CreatedAt.UTC().Format("2006-01-02 15:04:05"),
	}, nil
}

// ensureOrderConfirmed aligne la commande sur le succès paiement (PR4 Audit).
// No-op si pas d'order, order absente non bloquante seulement si orderRepo nil.
// Retourne une erreur si pending → confirmed échoue (pour retry).
func (uc *CompletePaymentUsecase) ensureOrderConfirmed(
	ctx context.Context,
	paymentEntity *entity.Payment,
	logger *zerolog.Logger,
) error {
	if paymentEntity.ReferenceType != nil && (*paymentEntity.ReferenceType == "installment" || *paymentEntity.ReferenceType == "credit_installment" || *paymentEntity.ReferenceType == "credit_down_payment") {
		return nil
	}
	if uc.orderRepo == nil || paymentEntity.OrderID == uuid.Nil {
		return nil
	}

	orderIDStr := paymentEntity.OrderID.String()
	order, err := uc.orderRepo.FindByID(ctx, orderIDStr)
	if err != nil || order == nil {
		logger.Warn().Err(err).Str("order_id", orderIDStr).Msg("ensureOrderConfirmed: order not found")
		return fmt.Errorf("order not found for payment: %w", err)
	}

	if order.Status != string(entity.OrderStatusPending) {
		return nil
	}

	order.Status = string(entity.OrderStatusConfirmed)
	acceptedAt := time.Now().UTC()
	order.AcceptedAt = &acceptedAt
	order.UpdatedAt = acceptedAt

	if err := confirmOrderConditionally(ctx, uc.orderRepo, order); err != nil {
		logger.Error().Err(err).Str("order_id", orderIDStr).Msg("ensureOrderConfirmed: failed to update order")
		return fmt.Errorf("failed to update order status: %w", err)
	}

	logger.Info().Str("order_id", orderIDStr).Msg("✅ Order confirmed after payment SUCCESS (/complete)")
	return nil
}

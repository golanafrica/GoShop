package paymentusecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// ShopPaymentSettingsRepository définit l'interface pour récupérer les settings
type ShopPaymentSettingsRepository interface {
	GetPaymentSettings(ctx context.Context, shopID uuid.UUID) (*entity.ShopPaymentSettings, error)
}

// InitiatePaymentUsecase initie un paiement pour une commande
type InitiatePaymentUsecase struct {
	paymentRepo     repository.PaymentRepository
	orderRepo       repository.OrderRepository
	registry        PaymentRegistry
	shopPaymentRepo ShopPaymentSettingsRepository
	escrowRepo      repository.EscrowAccountRepository
	uow             repository.UnitOfWork
}

// NewInitiatePaymentUsecase crée une nouvelle instance
func NewInitiatePaymentUsecase(
	paymentRepo repository.PaymentRepository,
	orderRepo repository.OrderRepository,
	registry PaymentRegistry,
	shopPaymentRepo ShopPaymentSettingsRepository,
	escrowRepo repository.EscrowAccountRepository,
) *InitiatePaymentUsecase {
	return &InitiatePaymentUsecase{
		paymentRepo:     paymentRepo,
		orderRepo:       orderRepo,
		registry:        registry,
		shopPaymentRepo: shopPaymentRepo,
		escrowRepo:      escrowRepo,
	}
}

func (uc *InitiatePaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *InitiatePaymentUsecase {
	uc.uow = uow
	return uc
}

func (uc *InitiatePaymentUsecase) runInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if uc.uow == nil {
		return fn(ctx)
	}
	return uc.uow.WithinTx(ctx, fn)
}

// Execute initie le paiement
func (uc *InitiatePaymentUsecase) Execute(ctx context.Context, req *paymentdto.InitiatePaymentRequest) (*paymentdto.InitiatePaymentResponse, error) {
	logger := zerolog.Ctx(ctx)

	// 1. Récupérer le shop du contexte (multi-tenant)
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	logger.Info().
		Str("shop_id", shop.ID.String()).
		Str("order_id", req.OrderID).
		Str("provider", string(req.Provider)).
		Msg("Initiating payment")

	// 2. Valider et convertir l'OrderID en UUID
	orderUUID, err := uuid.Parse(req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("invalid order_id: %w", err)
	}

	// 3. Récupérer la commande
	order, err := uc.orderRepo.FindByID(ctx, req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("order not found: %w", err)
	}
	if order.ShopID != shop.ID.String() {
		return nil, fmt.Errorf("order does not belong to shop")
	}
	switch entity.OrderStatus(order.Status) {
	case entity.OrderStatusCancelled, entity.OrderStatusRejected, entity.OrderStatusExpired:
		return nil, fmt.Errorf("cannot initiate payment for order in status %s", order.Status)
	}

	// 4. Vérifier que la commande n'a pas déjà un paiement actif
	existingPayments, err := uc.paymentRepo.FindByOrderID(ctx, orderUUID)
	if err != nil {
		return nil, fmt.Errorf("check existing payments: %w", err)
	}

	for _, p := range existingPayments {
		if p.Status == entity.PaymentStatusSuccess || p.Status == entity.PaymentStatusProcessing ||
			p.Status == entity.PaymentStatusPending {
			if p.Metadata != nil {
				if rec, ok := p.Metadata["reconciliation_required"].(bool); ok && rec {
					return nil, fmt.Errorf("order has a pending payment awaiting reconciliation")
				}
			}
			return nil, fmt.Errorf("order already has an active payment")
		}
	}

	// 5. Calculer le montant total de la commande
	totalCents := calculateOrderTotal(order)
	if totalCents <= 0 {
		return nil, fmt.Errorf("order total must be positive")
	}

	// 6. Créer l'entité Payment
	newPayment, err := entity.NewPayment(shop.ID, orderUUID, req.Provider, totalCents)
	if err != nil {
		return nil, fmt.Errorf("create payment entity: %w", err)
	}

	if newPayment.Currency != entity.CurrencyXOF && newPayment.Currency != entity.CurrencyXAF {
		return nil, fmt.Errorf("unsupported payment currency: %s", newPayment.Currency)
	}

	newPayment.CustomerPhone = &req.PhoneNumber
	if req.CustomerEmail != "" {
		newPayment.CustomerEmail = &req.CustomerEmail
	}
	if req.Description != "" {
		newPayment.Description = &req.Description
	}

	// Préparer les metadata dès le départ (operator, flow, otp…)
	newPayment.Metadata = make(map[string]interface{})
	if req.Metadata != nil {
		for k, v := range req.Metadata {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "otp", "pin", "escrow_pending", "escrow_created", "escrow_id", "provider_intent_id", "provider_transaction_id", "pay_in_channel", "commission_status", "commission_cents", "refunded_amount_cents", "webhook_external_id", "reference_type", "reference_id", "tranche_num", "installment_id":
				continue
			}
			newPayment.Metadata[k] = v
		}
	}

	// 7. Check availability before persistence: a disabled/unqualified
	// provider must not leave an orphan PENDING payment. This does not
	// initiate a PSP transaction.
	provider, err := uc.registry.GetAvailable(ctx, req.Provider)
	if err != nil {
		return nil, fmt.Errorf("provider not available: %w", err)
	}

	// 8. Persist before actually initiating the external payment. Once a
	// call may have been made, existing uncertain-init recovery still applies.
	if err := uc.paymentRepo.Create(ctx, newPayment); err != nil {
		return nil, fmt.Errorf("save payment: %w", err)
	}

	// 9. Initier le paiement auprès du provider
	providerReq := &payment.PaymentRequest{
		PaymentID:   newPayment.ID.String(),
		AmountCents: totalCents,
		Currency:    newPayment.Currency,
		PhoneNumber: req.PhoneNumber,
		CustomerRef: shop.OwnerID,
		Description: req.Description,
		CallbackURL: req.CallbackURL,
		Metadata: map[string]interface{}{
			"order_id": order.ID,
			"shop_id":  shop.ID.String(),
		},
	}

	// Fusionner les metadata de la requête (ex: flow, operator, otp)
	if req.Metadata != nil {
		for k, v := range req.Metadata {
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "order_id", "shop_id", "escrow_pending", "escrow_created", "escrow_id", "provider_intent_id", "provider_transaction_id", "pay_in_channel", "commission_status", "commission_cents", "refunded_amount_cents", "webhook_external_id", "reference_type", "reference_id", "tranche_num", "installment_id":
				continue
			}
			providerReq.Metadata[k] = v
		}
	}

	providerResp, err := provider.InitiatePayment(ctx, providerReq)
	if err != nil {
		// 🛡 PR 4 AUDIT : Gestion intelligente des erreurs prestataire
		var initUnknown *payment.ErrPaymentInitUnknown
		var initDefinitive *payment.ErrPaymentInitDefinitive

		if errors.As(err, &initUnknown) {
			// Résultat incertain (5xx, timeout, réseau). NE PAS marquer comme FAILED.
			// Le prestataire a peut-être accepté la demande. On laisse en PENDING/PROCESSING
			// pour que le scheduler de réconciliation puisse interroger le statut plus tard.
			logger.Error().Err(err).
				Str("payment_id", newPayment.ID.String()).
				Msg("CRITICAL: Payment initiation outcome UNKNOWN. Leaving as PENDING for reconciliation.")

			if newPayment.Metadata == nil {
				newPayment.Metadata = make(map[string]interface{})
			}
			newPayment.Metadata["reconciliation_required"] = true
			newPayment.Metadata["last_init_error"] = err.Error()

			if updateErr := uc.paymentRepo.Update(ctx, newPayment); updateErr != nil {
				logger.Error().Err(updateErr).Msg("Failed to update payment with reconciliation flag")
			}

			return nil, fmt.Errorf("payment initiation outcome uncertain (reconciliation required): %w", err)
		}

		if errors.As(err, &initDefinitive) {
			// Refus définitif (4xx) : on peut marquer comme FAILED en toute sécurité
			if markErr := newPayment.MarkFailed(err.Error()); markErr != nil {
				logger.Error().Err(markErr).Msg("Failed to mark payment as failed")
			}
			if updateErr := uc.paymentRepo.Update(ctx, newPayment); updateErr != nil {
				logger.Error().Err(updateErr).Msg("Failed to update payment")
			}
			return nil, fmt.Errorf("payment initiation definitively rejected: %w", err)
		}

		// Erreur locale (ex: json marshal, réseau avant envoi) : safe to fail
		if markErr := newPayment.MarkFailed(err.Error()); markErr != nil {
			logger.Error().Err(markErr).Msg("Failed to mark payment as failed")
		}
		if updateErr := uc.paymentRepo.Update(ctx, newPayment); updateErr != nil {
			logger.Error().Err(updateErr).Msg("Failed to update payment")
		}
		return nil, fmt.Errorf("initiate payment with provider: %w", err)
	}

	// 10. Mettre à jour la référence si elle existe
	if providerResp.ProviderRef != "" {
		newPayment.ProviderRef = &providerResp.ProviderRef
	}

	// 11. Fusionner les metadata du provider (sans écraser operator/flow/otp)
	if providerResp.Metadata != nil {
		for k, v := range providerResp.Metadata {
			newPayment.Metadata[k] = v
		}
	}

	// 12. Traitement du succès immédiat (ONE_STEP)
	finalizedInTx := false
	if providerResp.Status == entity.PaymentStatusSuccess {
		if err := newPayment.MarkSuccess(providerResp.ProviderRef); err != nil {
			return nil, fmt.Errorf("mark payment as success: %w", err)
		}

		providerFeesCents := (totalCents * 250) / 10000
		newPayment.ProviderFeesCents = providerFeesCents

		commissionRate := 250 // 2.5% par défaut
		if uc.shopPaymentRepo != nil {
			if settings, err := uc.shopPaymentRepo.GetPaymentSettings(ctx, shop.ID); err == nil && settings != nil {
				if settings.CashCommissionRate > 0 {
					commissionRate = settings.CashCommissionRate
				}
			}
		}

		commissionCents := (totalCents * int64(commissionRate)) / 10000
		grossAmountCents := totalCents - providerFeesCents
		netAmountCents := grossAmountCents - commissionCents

		txErr := uc.runInTx(ctx, func(txCtx context.Context) error {
			// Créer l'escrow si le montant net est > 0
			if netAmountCents > 0 && uc.escrowRepo != nil {
				orderID := orderUUID
				now := time.Now().UTC()

				escrow := &entity.EscrowAccount{
					ShopID:              shop.ID,
					OrderID:             &orderID,
					SourceType:          entity.EscrowSourceOrder,
					TotalAmountCents:    grossAmountCents,
					ReleasedAmountCents: 0,
					CommissionCents:     commissionCents,
					Status:              entity.EscrowAccountFundsHeld,
					FundsHeldAt:         now,
					CreatedAt:           now,
					UpdatedAt:           now,
				}

				if err := uc.escrowRepo.Create(txCtx, escrow); err != nil {
					return fmt.Errorf("create escrow: %w", err)
				}

				if newPayment.Metadata == nil {
					newPayment.Metadata = make(map[string]interface{})
				}
				newPayment.Metadata["escrow_created"] = true
				newPayment.CommissionStatus = entity.CommissionStatusEscrowRetained
				delete(newPayment.Metadata, "escrow_pending")
				newPayment.Metadata["escrow_id"] = escrow.ID.String()

				logger.Info().
					Str("escrow_id", escrow.ID.String()).
					Int64("gross_amount", grossAmountCents).
					Int64("provider_fees", providerFeesCents).
					Int64("commission", commissionCents).
					Int64("net_amount", netAmountCents).
					Msg("✅ Escrow created for ONE_STEP success (Dynamic fees)")
			}

			// 13. Confirmer la commande
			if uc.orderRepo != nil {
				orderToUpdate, err := uc.orderRepo.FindByID(txCtx, req.OrderID)
				if err == nil && orderToUpdate != nil && orderToUpdate.Status == string(entity.OrderStatusPending) {
					orderToUpdate.Status = string(entity.OrderStatusConfirmed)
					acceptedAt := time.Now().UTC()
					orderToUpdate.AcceptedAt = &acceptedAt
					orderToUpdate.UpdatedAt = acceptedAt

					if err := confirmOrderConditionally(txCtx, uc.orderRepo, orderToUpdate); err != nil {
						return fmt.Errorf("update order status to confirmed: %w", err)
					}
					logger.Info().
						Str("order_id", req.OrderID).
						Msg("✅ Order status automatically updated to 'confirmed' (ONE_STEP)")
				}
			}

			if err := uc.paymentRepo.Update(txCtx, newPayment); err != nil {
				return fmt.Errorf("update payment: %w", err)
			}

			return nil
		})

		if txErr != nil {
			logger.Error().Err(txErr).Msg("Critical: Failed to finalize ONE_STEP payment atomically")
			if newPayment.Metadata == nil {
				newPayment.Metadata = make(map[string]interface{})
			}
			delete(newPayment.Metadata, "escrow_created")
			delete(newPayment.Metadata, "escrow_id")
			newPayment.Metadata["escrow_pending"] = true
		} else {
			finalizedInTx = true
		}
	} else {
		// TWO_STEP ou ONE_STEP sans OTP : en attente
		if err := newPayment.MarkProcessing(); err != nil {
			return nil, fmt.Errorf("mark payment as processing: %w", err)
		}
	}

	// 14. Persister (Toujours exécuté, même si escrow a échoué, pour sauvegarder le statut 'success')
	if !finalizedInTx {
		if err := uc.paymentRepo.Update(ctx, newPayment); err != nil {
			return nil, fmt.Errorf("update payment: %w", err)
		}
	}

	logger.Info().
		Str("payment_id", newPayment.ID.String()).
		Str("provider_ref", providerResp.ProviderRef).
		Str("status", string(newPayment.Status)).
		Int64("amount_cents", totalCents).
		Msg("Payment initiated successfully with GLOBAL GoShop provider")

	// 15. Construire la réponse
	var expiresAt int64
	if newPayment.ExpiresAt != nil {
		expiresAt = newPayment.ExpiresAt.Unix()
	} else {
		expiresAt = time.Now().Add(30 * time.Minute).Unix()
	}

	return &paymentdto.InitiatePaymentResponse{
		PaymentID:   newPayment.ID.String(),
		ProviderRef: providerResp.ProviderRef,
		Status:      newPayment.Status,
		USSDCode:    providerResp.USSDCode,
		RedirectURL: providerResp.RedirectURL,
		ExpiresAt:   expiresAt,
		Message:     getMessageFromMetadata(newPayment.Metadata),
		Metadata:    newPayment.Metadata,
	}, nil
}

// Helpers

func calculateOrderTotal(order *entity.Order) int64 {
	var total int64
	for _, item := range order.Items {
		total += item.PriceCents * int64(item.Quantity)
	}
	return total
}

func getMessageFromMetadata(metadata map[string]interface{}) string {
	if metadata == nil {
		return "Payment initiated. Follow the instructions to complete."
	}
	if msg, ok := metadata["notification"]; ok {
		if s, ok := msg.(string); ok {
			return s
		}
	}
	return "Payment initiated. Follow the instructions to complete."
}

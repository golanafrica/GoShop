package orderusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// ============================================================
// SYNC ORDER PAYMENT USECASE
// ============================================================

// SyncOrderPaymentRequest représente la requête de synchronisation
type SyncOrderPaymentRequest struct {
	OrderID string `json:"order_id"`
}

// SyncOrderPaymentResponse représente la réponse après synchronisation
type SyncOrderPaymentResponse struct {
	OrderID       string `json:"order_id"`
	PaymentID     string `json:"payment_id"`
	OrderStatus   string `json:"order_status"`
	PaymentStatus string `json:"payment_status"`
	EscrowStatus  string `json:"escrow_status,omitempty"`
	Synced        bool   `json:"synced"`
	Message       string `json:"message"`
}

// SyncOrderPaymentUsecase synchronise le statut d'un paiement order
type SyncOrderPaymentUsecase struct {
	orderRepo          repository.OrderRepository
	paymentRepo        repository.PaymentRepository
	escrowRepo         repository.EscrowAccountRepository
	deliveryProofRepo  repository.DeliveryProofRepository
	paymentRegistry    paymentusecase.PaymentRegistry
	notifService       service.NotificationService
	txManager          repository.TxManager
	uow                repository.UnitOfWork
	commissionRateRepo repository.CommissionRateRepository // Phase 1 — optionnel nil-safe
}

// NewSyncOrderPaymentUsecase crée une nouvelle instance
func NewSyncOrderPaymentUsecase(
	orderRepo repository.OrderRepository,
	paymentRepo repository.PaymentRepository,
	escrowRepo repository.EscrowAccountRepository,
	deliveryProofRepo repository.DeliveryProofRepository,
	paymentRegistry paymentusecase.PaymentRegistry,
	notifService service.NotificationService,
	txManager repository.TxManager,
) *SyncOrderPaymentUsecase {
	return &SyncOrderPaymentUsecase{
		orderRepo:         orderRepo,
		paymentRepo:       paymentRepo,
		escrowRepo:        escrowRepo,
		deliveryProofRepo: deliveryProofRepo,
		paymentRegistry:   paymentRegistry,
		notifService:      notifService,
		txManager:         txManager,
	}
}

// WithUnitOfWork configure un UnitOfWork pour exécuter la transaction via WithinTx.
func (uc *SyncOrderPaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *SyncOrderPaymentUsecase {
	uc.uow = uow
	return uc
}

// WithCommissionRateRepo injecte les taux boutique pour online_payment (Phase 1)
func (uc *SyncOrderPaymentUsecase) WithCommissionRateRepo(r repository.CommissionRateRepository) *SyncOrderPaymentUsecase {
	uc.commissionRateRepo = r
	return uc
}

// Execute synchronise le statut du paiement et crée l'escrow si nécessaire
func (uc *SyncOrderPaymentUsecase) Execute(ctx context.Context, req *SyncOrderPaymentRequest) (*SyncOrderPaymentResponse, error) {
	logger := zerolog.Ctx(ctx)

	// 1. Récupérer le tenant (shop)
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	// 2. Récupérer l'order
	order, err := uc.orderRepo.FindByID(ctx, req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("order not found: %w", err)
	}

	// 3. Vérifier que l'order appartient au shop
	if order.ShopID != shop.ID.String() {
		return nil, fmt.Errorf("access denied: order does not belong to tenant shop")
	}

	// 4. Récupérer le paiement le plus pertinent
	orderUUID, err := uuid.Parse(req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("invalid order ID format: %w", err)
	}

	payment, err := uc.paymentRepo.FindBestPaymentForOrder(ctx, orderUUID)
	if err != nil {
		if errors.Is(err, repository.ErrPaymentNotFound) {
			return nil, fmt.Errorf("no payment found for order %s", req.OrderID)
		}
		return nil, fmt.Errorf("failed to find best payment for order: %w", err)
	}

	// 5. Si le payment est déjà success, vérifier l'escrow
	if payment.Status == entity.PaymentStatusSuccess {
		escrow, escrowErr := uc.escrowRepo.FindByOrderID(ctx, req.OrderID)
		if escrowErr != nil {
			// 🆕 PR-5 FIX : Erreur SQL ≠ escrow absent (fail-closed)
			if !errors.Is(escrowErr, sql.ErrNoRows) {
				logger.Error().Err(escrowErr).Str("order_id", req.OrderID).Msg("Failed to check escrow existence")
				return nil, fmt.Errorf("failed to check escrow status for order %s: %w", req.OrderID, escrowErr)
			}
			// sql.ErrNoRows → escrow vraiment absent
			escrow = nil
		}

		if escrow != nil {
			synced := false

			if order.Status == string(entity.OrderStatusPending) || order.Status == string(entity.OrderStatusPendingConfirmation) {
				if markErr := order.MarkAccepted(); markErr != nil {
					return nil, fmt.Errorf("failed to mark order accepted: %w", markErr)
				}
				if updateErr := uc.orderRepo.UpdateOrder(ctx, order); updateErr != nil {
					return nil, fmt.Errorf("failed to persist accepted order: %w", updateErr)
				}
				synced = true
				logger.Info().Str("order_id", req.OrderID).Msg("Order confirmed (already-success path)")
			}

			return &SyncOrderPaymentResponse{
				OrderID:       req.OrderID,
				PaymentID:     payment.ID.String(),
				OrderStatus:   order.Status,
				PaymentStatus: string(payment.Status),
				EscrowStatus:  string(escrow.Status),
				Synced:        synced,
				Message:       "Payment already confirmed, escrow exists",
			}, nil
		}

		// 🆕 PR-D : Paiement déjà success + commande déjà confirmée + escrow absent → réparer
		if order.Status == string(entity.OrderStatusConfirmed) {
			logger.Warn().
				Str("order_id", req.OrderID).
				Msg("Order confirmed but escrow missing — repairing")

			if err := uc.repairMissingEscrow(ctx, order, payment, shop); err != nil {
				return nil, fmt.Errorf("failed to repair missing escrow: %w", err)
			}

			return &SyncOrderPaymentResponse{
				OrderID:       req.OrderID,
				PaymentID:     payment.ID.String(),
				OrderStatus:   order.Status,
				PaymentStatus: string(payment.Status),
				EscrowStatus:  string(entity.EscrowAccountFundsHeld),
				Synced:        true,
				Message:       "Missing escrow repaired for already-confirmed order",
			}, nil
		}
	}

	// 6. Récupérer le provider
	provider, err := uc.paymentRegistry.GetAvailable(ctx, payment.Provider)
	if err != nil {
		return nil, fmt.Errorf("payment provider not available: %w", err)
	}

	// 7. Vérifier le statut auprès du provider
	providerRef := ""
	if payment.ProviderRef != nil {
		providerRef = *payment.ProviderRef
	}

	logger.Info().
		Str("provider_ref", providerRef).
		Str("order_id", req.OrderID).
		Msg("Checking payment status with provider")

	statusResp, err := provider.CheckStatus(ctx, providerRef)
	if err != nil {
		logger.Warn().Err(err).Str("provider_ref", providerRef).Msg("Failed to check status with provider")
		return &SyncOrderPaymentResponse{
			OrderID:       req.OrderID,
			PaymentID:     payment.ID.String(),
			OrderStatus:   order.Status,
			PaymentStatus: string(payment.Status),
			EscrowStatus:  "unknown",
			Synced:        false,
			Message:       "Failed to check status with provider: " + err.Error(),
		}, nil
	}

	logger.Info().
		Str("provider_status", string(statusResp.Status)).
		Str("order_status", order.Status).
		Msg("Payment status retrieved from provider")

	// 8. Si SUCCESS et order pas encore confirmée
	if statusResp.Status == entity.PaymentStatusSuccess && order.Status != string(entity.OrderStatusConfirmed) {
		logger.Info().
			Str("order_id", req.OrderID).
			Msg("Payment is SUCCESS, confirming order and creating escrow")

		var escrow *entity.EscrowAccount

		run := func(
			execCtx context.Context,
			orderRepoTx repository.OrderRepository,
			paymentRepoTx repository.PaymentRepository,
			escrowRepoTx repository.EscrowAccountRepository,
			deliveryProofRepoTx repository.DeliveryProofRepository,
		) error {
			now := time.Now().UTC()

			shopIDStr := shop.ID.String()
			rateBps := paymentusecase.ResolveOnlineCommissionBps(execCtx, uc.commissionRateRepo, shopIDStr, logger)
			providerFeesCents := payment.ProviderFeesCents

			settlement := paymentusecase.ComputeOrderSettlement(
				payment.AmountCents,
				providerFeesCents,
				rateBps,
			)

			// 8.1. Mettre à jour le payment
			payment.Status = entity.PaymentStatusSuccess
			payment.CompletedAt = &now
			payment.UpdatedAt = now
			payment.ProviderFeesCents = settlement.ProviderFeesCents
			payment.CommissionRateBps = settlement.CommissionRateBps
			payment.CommissionCents = settlement.CommissionCents
			if err := paymentRepoTx.Update(execCtx, payment); err != nil {
				return fmt.Errorf("failed to update payment: %w", err)
			}

			// 8.2. Mettre à jour l'order → confirmed
			if err := order.MarkAccepted(); err != nil {
				return fmt.Errorf("failed to mark order accepted: %w", err)
			}
			if err := orderRepoTx.UpdateOrder(execCtx, order); err != nil {
				return fmt.Errorf("failed to update order: %w", err)
			}

			// 8.3. Créer l'escrow
			logger.Info().
				Str("shop_id", shopIDStr).
				Int64("gross_cents", settlement.GrossCents).
				Int64("provider_fees_cents", settlement.ProviderFeesCents).
				Int("commission_rate_bps", settlement.CommissionRateBps).
				Int64("commission_cents", settlement.CommissionCents).
				Int64("escrow_total_cents", settlement.EscrowTotalCents).
				Int64("merchant_net_cents", settlement.MerchantNetCents).
				Msg("Escrow settlement resolved (Phase 2 / sync)")

			orderIDStr := req.OrderID
			escrow = &entity.EscrowAccount{
				ID:                  uuid.New(),
				OrderID:             &orderUUID,
				SourceType:          entity.EscrowSourceOrder,
				TotalAmountCents:    settlement.EscrowTotalCents,
				CommissionCents:     settlement.CommissionCents,
				ReleasedAmountCents: 0,
				Status:              entity.EscrowAccountFundsHeld,
				FundsHeldAt:         now,
				CreatedAt:           now,
				UpdatedAt:           now,
			}

			if err := escrowRepoTx.Create(execCtx, escrow); err != nil {
				return fmt.Errorf("failed to create escrow: %w", err)
			}

			// 8.4. Créer la delivery proof
			proof := &entity.DeliveryProof{
				ID:           uuid.New().String(),
				OrderID:      &orderIDStr,
				EscrowStatus: entity.EscrowPendingShipment,
				CreatedAt:    now,
				UpdatedAt:    now,
			}

			if err := deliveryProofRepoTx.Create(execCtx, proof); err != nil {
				return fmt.Errorf("failed to create delivery proof: %w", err)
			}

			return nil
		}

		if uc.uow != nil {
			if err = uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
				return run(txCtx, uc.orderRepo, uc.paymentRepo, uc.escrowRepo, uc.deliveryProofRepo)
			}); err != nil {
				return nil, err
			}
		} else {
			tx, err := uc.txManager.BeginTx(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed to start transaction: %w", err)
			}
			defer func() {
				if err != nil {
					_ = tx.Rollback()
				}
			}()

			orderRepoTx := uc.orderRepo.WithTX(tx)
			paymentRepoTx := uc.paymentRepo.WithTX(tx)
			escrowRepoTx := uc.escrowRepo.WithTX(tx)
			deliveryProofRepoTx := uc.deliveryProofRepo.WithTX(tx)

			if err = run(ctx, orderRepoTx, paymentRepoTx, escrowRepoTx, deliveryProofRepoTx); err != nil {
				return nil, err
			}

			// 8.5. Commit
			if err = tx.Commit(); err != nil {
				return nil, fmt.Errorf("failed to commit transaction: %w", err)
			}
		}

		// 8.6. Notification (fire-and-forget)
		if uc.notifService != nil {
			go func() {
				bgCtx := context.Background()
				_ = uc.notifService.NotifyOrderStatusChange(bgCtx, order, order.CustomerID, shop.ID)
			}()
		}

		return &SyncOrderPaymentResponse{
			OrderID:       req.OrderID,
			PaymentID:     payment.ID.String(),
			OrderStatus:   order.Status,
			PaymentStatus: string(payment.Status),
			EscrowStatus:  string(escrow.Status),
			Synced:        true,
			Message:       "Payment confirmed, escrow created (funds_held)",
		}, nil
	}

	// 9. Statut actuel
	return &SyncOrderPaymentResponse{
		OrderID:       req.OrderID,
		PaymentID:     payment.ID.String(),
		OrderStatus:   order.Status,
		PaymentStatus: string(payment.Status),
		EscrowStatus:  string(statusResp.Status),
		Synced:        false,
		Message:       fmt.Sprintf("Payment status is %s, no action needed", statusResp.Status),
	}, nil
}

// 🆕 PR-D : Répare un escrow manquant pour une commande déjà confirmée
func (uc *SyncOrderPaymentUsecase) repairMissingEscrow(
	ctx context.Context,
	order *entity.Order,
	payment *entity.Payment,
	shop *entity.Shop,
) error {
	logger := zerolog.Ctx(ctx)

	orderUUID, err := uuid.Parse(order.ID)
	if err != nil {
		return fmt.Errorf("invalid order ID during repair: %w", err)
	}

	orderIDStr := order.ID
	var escrowID uuid.UUID

	run := func(
		execCtx context.Context,
		escrowRepoTx repository.EscrowAccountRepository,
		deliveryProofRepoTx repository.DeliveryProofRepository,
	) error {
		now := time.Now().UTC()
		shopIDStr := shop.ID.String()
		rateBps := paymentusecase.ResolveOnlineCommissionBps(execCtx, uc.commissionRateRepo, shopIDStr, logger)
		providerFeesCents := payment.ProviderFeesCents

		settlement := paymentusecase.ComputeOrderSettlement(
			payment.AmountCents,
			providerFeesCents,
			rateBps,
		)

		escrow := &entity.EscrowAccount{
			ID:                  uuid.New(),
			OrderID:             &orderUUID,
			SourceType:          entity.EscrowSourceOrder,
			TotalAmountCents:    settlement.EscrowTotalCents,
			CommissionCents:     settlement.CommissionCents,
			ReleasedAmountCents: 0,
			Status:              entity.EscrowAccountFundsHeld,
			FundsHeldAt:         now,
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		escrowID = escrow.ID

		if err := escrowRepoTx.Create(execCtx, escrow); err != nil {
			return fmt.Errorf("create escrow during repair: %w", err)
		}

		proof := &entity.DeliveryProof{
			ID:           uuid.New().String(),
			OrderID:      &orderIDStr,
			EscrowStatus: entity.EscrowPendingShipment,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := deliveryProofRepoTx.Create(execCtx, proof); err != nil {
			return fmt.Errorf("create delivery proof during repair: %w", err)
		}

		return nil
	}

	if uc.uow != nil {
		if err = uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			return run(txCtx, uc.escrowRepo, uc.deliveryProofRepo)
		}); err != nil {
			return err
		}
	} else {
		tx, err := uc.txManager.BeginTx(ctx)
		if err != nil {
			return fmt.Errorf("begin repair tx: %w", err)
		}
		defer func() {
			if err != nil {
				_ = tx.Rollback()
			}
		}()

		escrowRepoTx := uc.escrowRepo.WithTX(tx)
		deliveryProofRepoTx := uc.deliveryProofRepo.WithTX(tx)

		if err = run(ctx, escrowRepoTx, deliveryProofRepoTx); err != nil {
			return err
		}

		if err = tx.Commit(); err != nil {
			return fmt.Errorf("commit escrow repair: %w", err)
		}
		err = nil
	}

	logger.Info().
		Str("order_id", orderIDStr).
		Str("escrow_id", escrowID.String()).
		Msg("Missing escrow repaired successfully")

	return nil
}

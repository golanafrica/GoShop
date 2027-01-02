package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type InstallmentShopLister interface {
	FindAllShopsAdmin(ctx context.Context, filters *repository.ShopAdminFilters) ([]*entity.Shop, int, error)
}

type AutoReleaseSummary struct {
	ShopsProcessed      int
	ShopFailures        int
	ReleasedCount       int
	DisputeBlockedCount int
	FailedOrderCount    int
}

type InstallmentAutoReleaseScheduler struct {
	orderRepo       repository.OrderRepository
	installmentRepo repository.OrderInstallmentRepository
	disputeRepo     repository.DisputeRepository
	releaseEscrowUC *installmentusecase.ReleaseEscrowFundsUsecase
	notifService    service.NotificationService
	logger          zerolog.Logger
	shopRepo        InstallmentShopLister
	paymentReconciler *installmentusecase.ReconcileInstallmentPaymentsUsecase
}

func NewInstallmentAutoReleaseScheduler(
	orderRepo repository.OrderRepository,
	installmentRepo repository.OrderInstallmentRepository,
	disputeRepo repository.DisputeRepository,
	releaseEscrowUC *installmentusecase.ReleaseEscrowFundsUsecase,
	notifService service.NotificationService,
	logger zerolog.Logger,
) *InstallmentAutoReleaseScheduler {
	return &InstallmentAutoReleaseScheduler{
		orderRepo:       orderRepo,
		installmentRepo: installmentRepo,
		disputeRepo:     disputeRepo,
		releaseEscrowUC: releaseEscrowUC,
		notifService:    notifService,
		logger:          logger,
	}
}
func (s *InstallmentAutoReleaseScheduler) WithShopRepo(shopRepo InstallmentShopLister) *InstallmentAutoReleaseScheduler {
	s.shopRepo = shopRepo
	return s
}

func (s *InstallmentAutoReleaseScheduler) WithPaymentReconciler(r *installmentusecase.ReconcileInstallmentPaymentsUsecase) *InstallmentAutoReleaseScheduler {
		s.paymentReconciler = r
	return s
}

func (s *InstallmentAutoReleaseScheduler) RunAutoRelease(ctx context.Context) error {
	_, err := s.RunAutoReleaseWithSummary(ctx)
	return err
}

func (s *InstallmentAutoReleaseScheduler) RunAutoReleaseWithSummary(ctx context.Context) (AutoReleaseSummary, error) {
	var summary AutoReleaseSummary
	var reconcileErrs []error
if s.paymentReconciler != nil {
	recSummary, recErr := s.paymentReconciler.Execute(ctx, 50)
if recErr != nil {
	s.logger.Error().Err(recErr).Msg("Installment payment reconciliation failed")
	reconcileErrs = append(reconcileErrs, fmt.Errorf("payment reconciliation: %w", recErr))
} else if recSummary != nil {
	s.logger.Info().
		Int("checked", recSummary.Checked).
		Int("reconciled", recSummary.Reconciled).
		Int("failed", recSummary.Failed).
		Msg("Installment payment reconciliation completed")
	if len(recSummary.Errors) > 0 {
		reconcileErrs = append(reconcileErrs, recSummary.Errors...)
	}
}
}
	if _, err := tenant.FromContext(ctx); err == nil {
		err := s.runAutoReleaseForTenant(ctx, &summary)
		summary.ShopsProcessed = 1
		if err != nil {
			summary.ShopFailures = 1
		}
		err = errors.Join(append(reconcileErrs, err)...)
		return summary, err
	}
	if s.shopRepo == nil {
		err := s.runAutoReleaseForTenant(ctx, &summary)
		summary.ShopsProcessed = 1
		if err != nil {
			summary.ShopFailures = 1
		}
		err = errors.Join(append(reconcileErrs, err)...)
		return summary, err
	}

	limit := 100
	offset := 0
	isActive := true
	var shopErrs []error
	shopErrs = append(shopErrs, reconcileErrs...)
	for {
		shops, total, err := s.shopRepo.FindAllShopsAdmin(ctx, &repository.ShopAdminFilters{
			IsActive: &isActive,
			Limit:    limit,
			Offset:   offset,
		})
		if err != nil {
			s.logger.Error().Err(err).Int("offset", offset).Msg("Failed to list active shops for installment auto-release")
			return summary, err
		}

		for _, shop := range shops {
			summary.ShopsProcessed++
			shopCtx := tenant.WithTenant(ctx, shop)
			if err := s.runAutoReleaseForTenant(shopCtx, &summary); err != nil {
				summary.ShopFailures++
				shopErrs = append(shopErrs, fmt.Errorf("shop %s: %w", shop.ID, err))
				s.logger.Error().Err(err).Str("shop_id", shop.ID.String()).Msg("Installment auto-release failed for shop")
			}
		}

		if len(shops) == 0 || offset+len(shops) >= total {
			break
		}
		offset += len(shops)
	}

	s.logger.Info().
		Int("shops_processed", summary.ShopsProcessed).
		Int("shop_failures", summary.ShopFailures).
		Int("released_count", summary.ReleasedCount).
		Int("dispute_blocked_count", summary.DisputeBlockedCount).
		Int("failed_order_count", summary.FailedOrderCount).
		Msg("Installment auto-release multi-shop summary")

	return summary, errors.Join(shopErrs...)
}

func (s *InstallmentAutoReleaseScheduler) runAutoReleaseForTenant(ctx context.Context, summary *AutoReleaseSummary) error {
	startTime := time.Now()
	s.logger.Info().Time("started_at", startTime).Msg("🚀 Starting installment auto-release check")

	orders, err := s.orderRepo.FindAll(ctx)
	if err != nil {
		s.logger.Error().Err(err).Msg("Failed to fetch orders for installment auto-release")
		return err
	}

	releasedCount := 0
	notifiedCount := 0

	for _, order := range orders {
		switch entity.OrderStatus(order.Status) {
		case entity.OrderStatusCancelled, entity.OrderStatusRejected, entity.OrderStatusExpired, entity.OrderStatusDisputed:
			continue
		}

		// 🆕 Vérification robuste : on ne traite que les commandes qui ont des tranches
		installments, err := s.installmentRepo.GetByOrderID(ctx, order.ID)
		if err != nil || len(installments) == 0 {
			continue // Ce n'est pas une commande en tranches
		}

		allPaid := true
		for _, inst := range installments {
			if !inst.IsPaid() {
				allPaid = false
				break
			}
		}

		if !allPaid {
			continue
		}

		var releaseDate time.Time
		if order.DeliveredAt != nil {
			if order.InstallmentReleaseDelayDays < entity.MinInstallmentReleaseDelayDays || order.InstallmentReleaseDelayDays > entity.MaxInstallmentReleaseDelayDays {
				if summary != nil {
					summary.FailedOrderCount++
				}
				s.logger.Error().
					Str("order_id", order.ID).
					Int("delay_days", order.InstallmentReleaseDelayDays).
					Msg("Refusing auto-release: missing or invalid installment_release_delay_days")
				continue
			}
			releaseDate = order.DeliveredAt.AddDate(0, 0, order.InstallmentReleaseDelayDays)
		} else {
			releaseDate = order.CreatedAt.AddDate(0, 0, 30) // Fallback de sécurité
		}

		now := time.Now().UTC()
		hoursUntilRelease := releaseDate.Sub(now).Hours()

		// Vérifier si on est dans la fenêtre de 24h avant libération
		if hoursUntilRelease > 0 && hoursUntilRelease <= 24 {
			orderUUID, parseErr := uuid.Parse(order.ID)
			if parseErr == nil {
				hasDispute, err := s.disputeRepo.ExistsByOrderID(ctx, orderUUID)
				if err != nil {
					s.logger.Warn().Err(err).Str("order_id", order.ID).Msg("Failed to check dispute for pre-release warning, skipping")
					continue
				}
				if !hasDispute {
					go s.notifyClientReleaseSoon(context.Background(), order, releaseDate)
					notifiedCount++
				}
			}
			continue
		}

		if now.Before(releaseDate) {
			continue
		}

		// Vérifier litige avant libération
		orderUUID, err := uuid.Parse(order.ID)
		if err != nil {
			s.logger.Warn().Err(err).Str("order_id", order.ID).Msg("Invalid order UUID, skipping")
			continue
		}

		hasDispute, err := s.disputeRepo.ExistsByOrderID(ctx, orderUUID)
		if err != nil {
			s.logger.Warn().Err(err).Str("order_id", order.ID).Msg("Failed to check dispute, skipping")
			continue
		}
		if hasDispute {
			if summary != nil {
				summary.DisputeBlockedCount++
			}
			s.logger.Info().Str("order_id", order.ID).Msg("⏭ Auto-release skipped: active dispute")
			continue
		}

		// Libérer les fonds
		_, err = s.releaseEscrowUC.Execute(ctx, order.ID)
		if err != nil {
			if summary != nil {
				summary.FailedOrderCount++
			}
			s.logger.Error().Err(err).Str("order_id", order.ID).Msg("Failed to auto-release")
			continue
		}

		if summary != nil {
			summary.ReleasedCount++
		}
		releasedCount++
		s.logger.Info().Str("order_id", order.ID).Msg("✅ Installment funds auto-released")
	}

	duration := time.Since(startTime)
	s.logger.Info().
		Int("released_count", releasedCount).
		Int("notified_count", notifiedCount).
		Int("duration_ms", int(duration.Milliseconds())).
		Msg("✅ Installment auto-release check completed")

	return nil
}

func (s *InstallmentAutoReleaseScheduler) notifyClientReleaseSoon(ctx context.Context, order *entity.Order, releaseDate time.Time) {
	if s.notifService == nil {
		return
	}

	shortOrderID := order.ID
	if len(shortOrderID) > 8 {
		shortOrderID = shortOrderID[:8]
	}

	subject := fmt.Sprintf("⏰ Rappel : Vérifiez votre commande #%s", shortOrderID)
	message := fmt.Sprintf(
		"La libération des fonds de votre commande #%s est prévue le %s. Si vous avez un problème avec le produit, signalez-le avant cette date.",
		shortOrderID, releaseDate.Format("02/01/2006 à 15h04"),
	)

	req := &service.NotificationRequest{
		Type:    "installment_release_soon",
		OrderID: order.ID,
		ShopID:  order.ShopID,
		Data: map[string]interface{}{
			"subject": subject,
			"message": message,
		},
	}

	if err := s.notifService.SendNotification(ctx, req); err != nil {
		s.logger.Warn().Err(err).Str("order_id", order.ID).Msg("Failed to send installment release notification")
	} else {
		s.logger.Info().
			Str("order_id", order.ID).
			Str("customer_id", order.CustomerID).
			Msg("📧 Client notification sent successfully: release in 24h")
	}
}

package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/rs/zerolog"
)

const refundRecoveryAdvisoryLockID = 99996

type RefundRecoveryScheduler struct {
	db            *sql.DB
	paymentRepo   repository.PaymentRepository
	registry      paymentusecase.PaymentRegistry
	logger        zerolog.Logger
	maxPerRun     int
	minAgeMinutes int
}

func NewRefundRecoveryScheduler(
	db *sql.DB,
	paymentRepo repository.PaymentRepository,
	registry paymentusecase.PaymentRegistry,
	logger zerolog.Logger,
) *RefundRecoveryScheduler {
	return &RefundRecoveryScheduler{
		db:            db,
		paymentRepo:   paymentRepo,
		registry:      registry,
		logger:        logger.With().Str("scheduler", "refund_recovery").Logger(),
		maxPerRun:     50,
		minAgeMinutes: 30,
	}
}

func (s *RefundRecoveryScheduler) Run(ctx context.Context) error {
	log := s.logger.With().Time("started_at", time.Now().UTC()).Logger()
	log.Info().Msg("Starting refund recovery job")

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to acquire DB conn: %w", err)
	}
	defer conn.Close()

	var acquired bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, refundRecoveryAdvisoryLockID).Scan(&acquired); err != nil {
		return fmt.Errorf("advisory lock error: %w", err)
	}
	if !acquired {
		log.Info().Msg("Another instance holds the lock, skipping")
		return nil
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, refundRecoveryAdvisoryLockID)
	}()

	stuck, err := s.paymentRepo.FindStuckPendingRefunds(ctx, s.minAgeMinutes, s.maxPerRun)
	if err != nil {
		return fmt.Errorf("FindStuckPendingRefunds failed: %w", err)
	}

	log.Info().Int("count", len(stuck)).Msg("Loaded stuck refunds")

	marked, failed := 0, 0
	var jobErrs []error

	for _, refund := range stuck {
		if err := s.processOne(ctx, refund); err != nil {
			log.Error().Err(err).Str("refund_id", refund.ID.String()).Msg("Refund recovery failed")
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("refund %s: %w", refund.ID, err))
		} else {
			marked++
		}
	}

	log.Info().Int("marked_or_resolved", marked).Int("failed", failed).Msg("Refund recovery job completed")

	if len(jobErrs) > 0 {
		return fmt.Errorf("refund recovery completed with %d failures: %w", failed, errors.Join(jobErrs...))
	}
	return nil
}

func (s *RefundRecoveryScheduler) processOne(ctx context.Context, refund *entity.PaymentRefund) error {
	log := s.logger.With().
		Str("refund_id", refund.ID.String()).
		Str("payment_id", refund.PaymentID.String()).
		Logger()

	// 1. Charger le paiement pour obtenir le provider et le provider_ref
	payment, err := s.paymentRepo.FindByID(ctx, refund.PaymentID)
	if err != nil {
		return s.markReconciliation(ctx, refund, fmt.Sprintf("load payment failed: %v", err))
	}

	if payment.ProviderRef == nil || *payment.ProviderRef == "" {
		return s.markReconciliation(ctx, refund, "missing provider_ref — manual check required")
	}

	// 2. Obtenir le provider
	provider, err := s.registry.Get(payment.Provider)
	if err != nil {
		return s.markReconciliation(ctx, refund, fmt.Sprintf("provider not found: %v", err))
	}

	// 3. Vérification du statut côté provider (Fail-closed en cas d'erreur)
	status, err := provider.CheckStatus(ctx, *payment.ProviderRef)
	if err != nil {
		log.Warn().Err(err).Msg("Provider CheckStatus failed during refund recovery")
		return s.markReconciliation(ctx, refund, fmt.Sprintf("provider check failed: %v", err))
	}

	// 4. Interprétation du statut retourné par le provider
	switch status.Status {
	case entity.PaymentStatusRefunded:
		// Le provider confirme que le remboursement a réussi → finaliser localement
		if err := s.paymentRepo.UpdatePaymentRefundStatus(ctx, refund.ID, entity.PaymentRefundCompleted, ""); err != nil {
			return fmt.Errorf("mark refund completed after provider confirm: %w", err)
		}
		log.Info().Msg("Refund confirmed by provider and marked completed")
		return nil

	case entity.PaymentStatusFailed, entity.PaymentStatusCancelled:
		// Le provider indique que le remboursement a échoué ou a été annulé
		reason := status.FailureReason
		if reason == "" {
			reason = "provider indicated refund failed or cancelled"
		}
		if err := s.paymentRepo.UpdatePaymentRefundStatus(ctx, refund.ID, entity.PaymentRefundFailed, reason); err != nil {
			return fmt.Errorf("mark refund failed based on provider status: %w", err)
		}
		log.Info().Msg("Refund marked failed based on provider status")
		return nil

	default:
		// Statut toujours en cours ou inconnu → on passe en réconciliation manuelle
		return s.markReconciliation(ctx, refund, fmt.Sprintf("provider status still %s — manual check required", status.Status))
	}
}

func (s *RefundRecoveryScheduler) markReconciliation(ctx context.Context, refund *entity.PaymentRefund, reason string) error {
	return s.paymentRepo.UpdatePaymentRefundStatus(
		ctx,
		refund.ID,
		entity.PaymentRefundReconciliationRequired,
		reason,
	)
}

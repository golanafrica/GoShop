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
	logger        zerolog.Logger
	maxPerRun     int
	minAgeMinutes int
}

func NewRefundRecoveryScheduler(
	db *sql.DB,
	paymentRepo repository.PaymentRepository,
	_ paymentusecase.PaymentRegistry, // retained for existing scheduler wiring
	logger zerolog.Logger,
) *RefundRecoveryScheduler {
	return &RefundRecoveryScheduler{
		db:            db,
		paymentRepo:   paymentRepo,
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
		if refund == nil {
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("nil refund returned by recovery query"))
			continue
		}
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
	if refund == nil {
		return fmt.Errorf("refund recovery received nil refund")
	}
	if refund.Status != entity.PaymentRefundPending {
		return fmt.Errorf("refund recovery expected pending refund, got %s", refund.Status)
	}

	// The provider reference belongs to the original pay-in, not to a unique
	// refund/cash-out operation. CheckStatus on that reference cannot establish
	// whether this particular refund succeeded, failed, or was never submitted.
	// The Provider contract currently exposes no refund-specific status lookup.
	// Never resend the refund, reverse its reservation, or infer terminal status.
	reason := "refund-specific provider outcome unavailable; reconcile refund/cash-out reference and amount manually"
	s.logger.Warn().
		Str("refund_id", refund.ID.String()).
		Str("payment_id", refund.PaymentID.String()).
		Str("shop_id", refund.ShopID.String()).
		Msg("Refund outcome unknown; preserving reservation for reconciliation")
	return s.markReconciliation(ctx, refund, reason)
}

func (s *RefundRecoveryScheduler) markReconciliation(ctx context.Context, refund *entity.PaymentRefund, reason string) error {
	return s.paymentRepo.UpdatePaymentRefundStatus(
		ctx,
		refund.ID,
		entity.PaymentRefundReconciliationRequired,
		reason,
	)
}

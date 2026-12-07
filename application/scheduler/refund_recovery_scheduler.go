package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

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
		if err := s.processOne(ctx, refund); err != nil {
			log.Error().Err(err).Str("refund_id", refund.ID.String()).Msg("Refund recovery failed")
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("refund %s: %w", refund.ID, err))
		} else {
			marked++
		}
	}

	log.Info().Int("marked_for_reconciliation", marked).Int("failed", failed).Msg("Refund recovery job completed")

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

	if refund.Status == entity.PaymentRefundReconciliationRequired {
		log.Debug().Msg("Already marked for reconciliation, skipping")
		return nil
	}

	err := s.paymentRepo.UpdatePaymentRefundStatus(
		ctx,
		refund.ID,
		entity.PaymentRefundReconciliationRequired,
		"stuck refund detected by recovery job — manual provider check required",
	)
	if err != nil {
		return fmt.Errorf("failed to mark refund as reconciliation_required: %w", err)
	}

	log.Warn().
		Int64("amount_cents", refund.AmountCents).
		Msg("Stuck refund marked for manual reconciliation")

	return nil
}

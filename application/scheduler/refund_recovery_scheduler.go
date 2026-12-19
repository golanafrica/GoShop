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

func (s *RefundRecoveryScheduler) Run(ctx context.Context) (err error) {
	log := s.logger.With().Time("started_at", time.Now().UTC()).Logger()
	log.Info().Msg("Starting refund recovery job")

	// A transaction-scoped advisory lock is released by PostgreSQL on
	// rollback (including database/sql's rollback on context cancellation).
	// Never return a session-locked connection to the pool. The lock
	// transaction is separate from per-refund writes, so completed rows
	// survive a later failure and are safe to skip on the next run.
	if _, ok := s.paymentRepo.(repository.LegacyRefundRecoveryRepository); !ok {
		return fmt.Errorf("legacy refund recovery repository unavailable")
	}
	lockTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin refund recovery lock transaction: %w", err)
	}
	defer func() {
		if rbErr := lockTx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback refund recovery lock: %w", rbErr))
		}
	}()

	var acquired bool
	if err := lockTx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, refundRecoveryAdvisoryLockID).Scan(&acquired); err != nil {
		return fmt.Errorf("advisory lock error: %w", err)
	}
	if !acquired {
		log.Info().Msg("Another instance holds the lock, skipping")
		return nil
	}

	stuck, err := s.paymentRepo.FindStuckPendingRefunds(ctx, s.minAgeMinutes, s.maxPerRun)
	if err != nil {
		return fmt.Errorf("FindStuckPendingRefunds failed: %w", err)
	}

	log.Info().Int("count", len(stuck)).Msg("Loaded stuck refunds")

	marked, skipped, failed := 0, 0, 0
	var jobErrs []error

	for _, refund := range stuck {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, errors.Join(jobErrs...))
		}
		if refund == nil {
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("nil refund returned by recovery query"))
			continue
		}
		changed, err := s.processOne(ctx, refund)
		if err != nil {
			log.Error().Err(err).Str("refund_id", refund.ID.String()).Msg("Refund recovery failed")
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("refund %s: %w", refund.ID, err))
		} else if changed {
			marked++
		} else {
			skipped++
		}
	}

	log.Info().Int("marked_for_review", marked).Int("changed_since_scan", skipped).Int("failed", failed).Msg("Refund recovery job completed")

	if len(jobErrs) > 0 {
		return fmt.Errorf("refund recovery completed with %d failures: %w", failed, errors.Join(jobErrs...))
	}
	return ctx.Err()
}

func (s *RefundRecoveryScheduler) processOne(ctx context.Context, refund *entity.PaymentRefund) (bool, error) {
	if refund == nil {
		return false, fmt.Errorf("refund recovery received nil refund")
	}
	if refund.Status != entity.PaymentRefundPending {
		return false, fmt.Errorf("refund recovery expected pending refund, got %s", refund.Status)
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
	writer, ok := s.paymentRepo.(repository.LegacyRefundRecoveryRepository)
	if !ok {
		return false, fmt.Errorf("legacy refund recovery repository unavailable")
	}
	return writer.MarkLegacyPendingRefundForReconciliation(ctx, refund, s.minAgeMinutes, reason)
}

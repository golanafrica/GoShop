package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/repository"

	"github.com/rs/zerolog"
)

const webhookRecoveryAdvisoryLockID = 99997

type WebhookRecoveryScheduler struct {
	db               *sql.DB
	paymentRepo      repository.PaymentRepository
	processWebhookUC *paymentusecase.ProcessWebhookUsecase
	logger           zerolog.Logger
	maxPerRun        int
	minAgeMinutes    int
}

func NewWebhookRecoveryScheduler(
	db *sql.DB,
	paymentRepo repository.PaymentRepository,
	processWebhookUC *paymentusecase.ProcessWebhookUsecase,
	logger zerolog.Logger,
) *WebhookRecoveryScheduler {
	return &WebhookRecoveryScheduler{
		db:               db,
		paymentRepo:      paymentRepo,
		processWebhookUC: processWebhookUC,
		logger:           logger.With().Str("scheduler", "webhook_recovery").Logger(),
		maxPerRun:        50,
		minAgeMinutes:    15,
	}
}

func (s *WebhookRecoveryScheduler) Run(ctx context.Context) error {
	log := s.logger.With().Time("started_at", time.Now().UTC()).Logger()
	log.Info().Msg("Starting webhook recovery job")

	conn, err := s.db.Conn(ctx)
	if err != nil {
		log.Error().Err(err).Msg("Failed to acquire DB conn for advisory lock")
		return fmt.Errorf("failed to acquire DB conn: %w", err)
	}
	defer conn.Close()

	var acquired bool
	err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, webhookRecoveryAdvisoryLockID).Scan(&acquired)
	if err != nil {
		log.Error().Err(err).Msg("Advisory lock error")
		return fmt.Errorf("advisory lock error: %w", err)
	}
	if !acquired {
		log.Info().Msg("Another instance holds the lock, skipping")
		return nil
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, webhookRecoveryAdvisoryLockID)
	}()

	stuckWebhooks, err := s.paymentRepo.FindStuckWebhooks(ctx, s.minAgeMinutes, s.maxPerRun)
	if err != nil {
		log.Error().Err(err).Msg("FindStuckWebhooks failed")
		return fmt.Errorf("FindStuckWebhooks failed: %w", err)
	}

	log.Info().Int("count", len(stuckWebhooks)).Msg("Loaded stuck webhooks")

	recovered, failed, deadLettered := 0, 0, 0
	var jobErrs []error

	const maxRetries = 5
	for _, wh := range stuckWebhooks {
		// Recover the crash window between exhausting the retry budget and
		// writing the DLQ marker. Do not dispatch another attempt in that case.
		if wh.RetryCount >= maxRetries {
			if err := s.paymentRepo.MarkWebhookDeadLetter(ctx, wh.Provider, wh.ExternalID, "retry budget exhausted; previous outcome unresolved"); err != nil {
				log.Error().Err(err).Str("external_id", wh.ExternalID).Msg("Failed to dead-letter exhausted webhook")
				failed++
				jobErrs = append(jobErrs, fmt.Errorf("webhook %s: dead letter: %w", wh.ExternalID, err))
			} else {
				deadLettered++
			}
			continue
		}
		// 🆕 PR-115/129/134 : Fail-closed — ne pas traiter si l'incrément échoue
		if incErr := s.paymentRepo.IncrementWebhookRetryCount(ctx, wh.Provider, wh.ExternalID); incErr != nil {
			log.Error().Err(incErr).Str("external_id", wh.ExternalID).Msg("Failed to increment retry count — skipping webhook")
			failed++
			jobErrs = append(jobErrs, fmt.Errorf("webhook %s: increment retry: %w", wh.ExternalID, incErr))
			continue
		}

		if err := s.processOne(ctx, wh); err != nil {
			log.Error().Err(err).Str("external_id", wh.ExternalID).Msg("Webhook recovery failed")

			// 🆕 PR-134 : Ne marquer DLQ que si on a atteint le max de tentatives
			currentRetry, countErr := s.paymentRepo.GetWebhookRetryCount(ctx, wh.Provider, wh.ExternalID)
			if countErr != nil {
				log.Error().Err(countErr).Str("external_id", wh.ExternalID).Msg("Failed to read retry count after failure")
				failed++
				jobErrs = append(jobErrs, fmt.Errorf("webhook %s: get retry count: %w", wh.ExternalID, countErr))
				continue
			}

			if currentRetry >= maxRetries {
				if markErr := s.paymentRepo.MarkWebhookDeadLetter(ctx, wh.Provider, wh.ExternalID, err.Error()); markErr != nil {
					log.Error().Err(markErr).Str("external_id", wh.ExternalID).Msg("Failed to mark webhook as dead letter")
				} else {
					log.Warn().
						Str("external_id", wh.ExternalID).
						Str("provider", string(wh.Provider)).
						Int("retry_count", currentRetry).
						Msg("WEBHOOK DEAD-LETTERED — manual requeue required")
					deadLettered++
				}
			} else {
				log.Info().
					Str("external_id", wh.ExternalID).
					Int("retry_count", currentRetry).
					Int("max_retries", maxRetries).
					Msg("Webhook recovery failed — will retry later")
			}

			failed++
			jobErrs = append(jobErrs, fmt.Errorf("webhook %s: %w", wh.ExternalID, err))
		} else {
			recovered++
		}
	}

	log.Info().
		Int("recovered", recovered).
		Int("failed", failed).
		Int("dead_lettered", deadLettered).
		Msg("Webhook recovery job completed")

	if len(jobErrs) > 0 {
		return fmt.Errorf("webhook recovery completed with %d failures: %w", failed, errors.Join(jobErrs...))
	}

	return nil
}

func (s *WebhookRecoveryScheduler) processOne(ctx context.Context, wh *repository.StuckWebhook) error {
	log := s.logger.With().Str("external_id", wh.ExternalID).Logger()

	var payloadMap map[string]interface{}
	if err := json.Unmarshal([]byte(wh.Payload), &payloadMap); err != nil {
		return fmt.Errorf("failed to unmarshal payload: %w", err)
	}

	rawPayload, ok := payloadMap["raw"].(string)
	if !ok {
		return fmt.Errorf("payload missing 'raw' key")
	}

	err := s.processWebhookUC.Execute(ctx, wh.Provider, []byte(rawPayload), wh.Signature)
	if err != nil {
		return fmt.Errorf("process webhook failed: %w", err)
	}

	log.Info().Msg("Webhook recovered successfully")
	return nil
}

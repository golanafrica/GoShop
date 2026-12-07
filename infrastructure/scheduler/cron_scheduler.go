package scheduler

import (
	"context"

	appscheduler "Goshop/application/scheduler"

	"github.com/robfig/cron/v3"
	"github.com/rs/zerolog"
)

// CronScheduler gere les taches planifiees avec cron
type CronScheduler struct {
	cron                        *cron.Cron
	commissionSched             *appscheduler.CommissionScheduler
	onlinePaymentSched          *appscheduler.OnlinePaymentScheduler
	tontineSched                *appscheduler.TontineScheduler
	escrowAutoReleaseSched      *appscheduler.EscrowAutoReleaseScheduler
	installmentAutoReleaseSched *appscheduler.InstallmentAutoReleaseScheduler
	walletGraceExpirySched      *appscheduler.WalletGraceExpiryScheduler
	compensationPendingSched    *appscheduler.CompensationPendingScheduler
	withdrawalReconcilSched     *appscheduler.WithdrawalReconciliationScheduler
	notificationRetrySched      *appscheduler.NotificationRetryScheduler
	paymentReconcilSched        *appscheduler.PaymentReconciliationScheduler
	webhookRecoverySched        *appscheduler.WebhookRecoveryScheduler // 🆕 PR-3
	refundRecoverySched         *appscheduler.RefundRecoveryScheduler  // 🆕 PR-111
	logger                      zerolog.Logger
	scheduleCron                string
	onlinePaymentSchedule       string
	tontineSchedule             string
	escrowAutoReleaseSchedule   string
	installmentSchedule         string
	walletGraceExpirySchedule   string
	compensationPendingSchedule string
	withdrawalReconcilSchedule  string
	notificationRetrySchedule   string
	paymentReconcilSchedule     string
	webhookRecoverySchedule     string // 🆕 PR-3
	refundRecoverySchedule      string // 🆕 PR-111
}

// NewCronScheduler cree une nouvelle instance
func NewCronScheduler(
	commissionSched *appscheduler.CommissionScheduler,
	onlinePaymentSched *appscheduler.OnlinePaymentScheduler,
	tontineSched *appscheduler.TontineScheduler,
	escrowAutoReleaseSched *appscheduler.EscrowAutoReleaseScheduler,
	installmentAutoReleaseSched *appscheduler.InstallmentAutoReleaseScheduler,
	walletGraceExpirySched *appscheduler.WalletGraceExpiryScheduler,
	compensationPendingSched *appscheduler.CompensationPendingScheduler,
	withdrawalReconcilSched *appscheduler.WithdrawalReconciliationScheduler,
	notificationRetrySched *appscheduler.NotificationRetryScheduler,
	paymentReconcilSched *appscheduler.PaymentReconciliationScheduler,
	webhookRecoverySched *appscheduler.WebhookRecoveryScheduler, // 🆕 PR-3
	refundRecoverySched *appscheduler.RefundRecoveryScheduler, // 🆕 PR-111
	logger zerolog.Logger,
	scheduleCron string,
	onlinePaymentSchedule string,
	tontineSchedule string,
	escrowAutoReleaseSchedule string,
	installmentSchedule string,
	walletGraceExpirySchedule string,
	compensationPendingSchedule string,
	withdrawalReconcilSchedule string,
	notificationRetrySchedule string,
	paymentReconcilSchedule string,
	webhookRecoverySchedule string, // 🆕 PR-3
	refundRecoverySchedule string, // 🆕 PR-111
) *CronScheduler {

	if scheduleCron == "" {
		scheduleCron = "0 2 * * *"
	}
	if onlinePaymentSchedule == "" {
		onlinePaymentSchedule = "0 */1 * * *"
	}
	if tontineSchedule == "" {
		tontineSchedule = "*/30 * * * *"
	}
	if escrowAutoReleaseSchedule == "" {
		escrowAutoReleaseSchedule = "0 */6 * * *"
	}
	if installmentSchedule == "" {
		installmentSchedule = "0 */6 * * *"
	}
	if walletGraceExpirySchedule == "" {
		walletGraceExpirySchedule = "0 */6 * * *"
	}
	if compensationPendingSchedule == "" {
		compensationPendingSchedule = "*/5 * * * *"
	}
	if withdrawalReconcilSchedule == "" {
		withdrawalReconcilSchedule = "*/10 * * * *"
	}
	if notificationRetrySchedule == "" {
		notificationRetrySchedule = "*/15 * * * *"
	}
	if paymentReconcilSchedule == "" {
		paymentReconcilSchedule = "*/5 * * * *"
	}
	if webhookRecoverySchedule == "" {
		webhookRecoverySchedule = "*/10 * * * *"
	}
	if refundRecoverySchedule == "" {
		refundRecoverySchedule = "*/15 * * * *"
	}

	return &CronScheduler{
		cron:                        cron.New(),
		commissionSched:             commissionSched,
		onlinePaymentSched:          onlinePaymentSched,
		tontineSched:                tontineSched,
		escrowAutoReleaseSched:      escrowAutoReleaseSched,
		installmentAutoReleaseSched: installmentAutoReleaseSched,
		walletGraceExpirySched:      walletGraceExpirySched,
		compensationPendingSched:    compensationPendingSched,
		withdrawalReconcilSched:     withdrawalReconcilSched,
		notificationRetrySched:      notificationRetrySched,
		paymentReconcilSched:        paymentReconcilSched,
		webhookRecoverySched:        webhookRecoverySched,
		refundRecoverySched:         refundRecoverySched, // 🆕 PR-111
		logger:                      logger.With().Str("component", "cron_scheduler").Logger(),
		scheduleCron:                scheduleCron,
		onlinePaymentSchedule:       onlinePaymentSchedule,
		tontineSchedule:             tontineSchedule,
		escrowAutoReleaseSchedule:   escrowAutoReleaseSchedule,
		installmentSchedule:         installmentSchedule,
		walletGraceExpirySchedule:   walletGraceExpirySchedule,
		compensationPendingSchedule: compensationPendingSchedule,
		withdrawalReconcilSchedule:  withdrawalReconcilSchedule,
		notificationRetrySchedule:   notificationRetrySchedule,
		paymentReconcilSchedule:     paymentReconcilSchedule,
		webhookRecoverySchedule:     webhookRecoverySchedule,
		refundRecoverySchedule:      refundRecoverySchedule, // 🆕 PR-111
	}
}

// Start demarre le scheduler
func (s *CronScheduler) Start() error {
	s.logger.Info().
		Str("cod_schedule", s.scheduleCron).
		Str("online_payment_schedule", s.onlinePaymentSchedule).
		Str("tontine_schedule", s.tontineSchedule).
		Str("escrow_auto_release_schedule", s.escrowAutoReleaseSchedule).
		Str("installment_schedule", s.installmentSchedule).
		Str("wallet_grace_expiry_schedule", s.walletGraceExpirySchedule).
		Str("compensation_pending_schedule", s.compensationPendingSchedule).
		Str("withdrawal_reconcil_schedule", s.withdrawalReconcilSchedule).
		Str("notification_retry_schedule", s.notificationRetrySchedule).
		Str("payment_reconcil_schedule", s.paymentReconcilSchedule).
		Str("webhook_recovery_schedule", s.webhookRecoverySchedule).
		Str("refund_recovery_schedule", s.refundRecoverySchedule). // 🆕 PR-111
		Msg("Starting cron scheduler")

	// 1. COD
	_, err := s.cron.AddFunc(s.scheduleCron, func() {
		s.logger.Info().Msg("Cron trigger: COD commission collection")
		ctx := context.Background()
		if err := s.commissionSched.RunNightlyCollection(ctx); err != nil {
			s.logger.Error().Err(err).Msg("COD commission collection failed")
		}
	})
	if err != nil {
		return err
	}

	// 2. Online Payment
	if s.onlinePaymentSched != nil {
		_, err = s.cron.AddFunc(s.onlinePaymentSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Online payment commission collection")
			ctx := context.Background()
			if err := s.onlinePaymentSched.RunCollection(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Online payment commission collection failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 3. Tontine
	if s.tontineSched != nil {
		_, err = s.cron.AddFunc(s.tontineSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Tontine commission collection")
			ctx := context.Background()
			if err := s.tontineSched.RunCollection(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Tontine commission collection failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 4. Escrow Auto-Release
	if s.escrowAutoReleaseSched != nil {
		_, err = s.cron.AddFunc(s.escrowAutoReleaseSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Escrow auto-release")
			ctx := context.Background()
			if err := s.escrowAutoReleaseSched.RunAutoRelease(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Escrow auto-release failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 5. Installment Auto-Release
	if s.installmentAutoReleaseSched != nil {
		_, err = s.cron.AddFunc(s.installmentSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Installment auto-release")
			ctx := context.Background()
			if err := s.installmentAutoReleaseSched.RunAutoRelease(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Installment auto-release failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 6. Wallet Grace Expiry
	if s.walletGraceExpirySched != nil {
		_, err = s.cron.AddFunc(s.walletGraceExpirySchedule, func() {
			s.logger.Info().Msg("Cron trigger: Wallet grace expiry check")
			s.walletGraceExpirySched.Run()
		})
		if err != nil {
			return err
		}
	}

	// 7. Compensation pending retry
	if s.compensationPendingSched != nil {
		_, err = s.cron.AddFunc(s.compensationPendingSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Compensation pending retry")
			ctx := context.Background()
			if err := s.compensationPendingSched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Compensation pending retry failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 8. Withdrawal Reconciliation
	if s.withdrawalReconcilSched != nil {
		_, err = s.cron.AddFunc(s.withdrawalReconcilSchedule, func() {
			s.logger.Info().Msg("Cron trigger: Withdrawal reconciliation check")
			ctx := context.Background()
			if err := s.withdrawalReconcilSched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Withdrawal reconciliation failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 9. ONE_STEP payment reconciliation
	if s.paymentReconcilSched != nil {
		_, err = s.cron.AddFunc(s.paymentReconcilSchedule, func() {
			s.logger.Info().Msg("Cron trigger: ONE_STEP payment reconciliation")
			ctx := context.Background()
			if err := s.paymentReconcilSched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Payment reconciliation failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 10. Notification Retry
	if s.notificationRetrySched != nil {
		_, err = s.cron.AddFunc(s.notificationRetrySchedule, func() {
			s.logger.Info().Msg("Cron trigger: Notification retry check")
			ctx := context.Background()
			if err := s.notificationRetrySched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Notification retry failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 11. Webhook Recovery
	if s.webhookRecoverySched != nil {
		_, err = s.cron.AddFunc(s.webhookRecoverySchedule, func() {
			s.logger.Info().Msg("Cron trigger: Webhook recovery check")
			ctx := context.Background()
			if err := s.webhookRecoverySched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Webhook recovery failed")
			}
		})
		if err != nil {
			return err
		}
	}

	// 12. 🆕 PR-111 : Refund Recovery
	if s.refundRecoverySched != nil {
		_, err = s.cron.AddFunc(s.refundRecoverySchedule, func() {
			s.logger.Info().Msg("Cron trigger: Refund recovery check")
			ctx := context.Background()
			if err := s.refundRecoverySched.Run(ctx); err != nil {
				s.logger.Error().Err(err).Msg("Refund recovery failed")
			}
		})
		if err != nil {
			return err
		}
	}

	s.cron.Start()
	s.logger.Info().Msg("Cron scheduler started successfully")
	return nil
}

// Stop arrete proprement le scheduler
func (s *CronScheduler) Stop() {
	s.logger.Info().Msg("Stopping cron scheduler...")
	ctx := s.cron.Stop()
	<-ctx.Done()
	s.logger.Info().Msg("Cron scheduler stopped")
}

// RunCompensationPendingNow declenche le job compensation_pending (admin/E2E, synchrone).
func (s *CronScheduler) RunCompensationPendingNow() {
	if s.compensationPendingSched == nil {
		s.logger.Warn().Msg("compensationPendingSched is nil, skip")
		return
	}
	ctx := context.Background()
	if err := s.compensationPendingSched.Run(ctx); err != nil {
		s.logger.Error().Err(err).Msg("Compensation pending manual run failed")
	}
}

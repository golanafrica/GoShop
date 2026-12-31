package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/rs/zerolog"
)

// RefundPaymentUsecase gère les remboursements
type RefundPaymentUsecase struct {
	paymentRepo repository.PaymentRepository
	registry    PaymentRegistry
	txManager   repository.TxManager
	uow repository.UnitOfWork
	orderRepo repository.OrderRepository
}

// NewRefundPaymentUsecase crée une nouvelle instance
func NewRefundPaymentUsecase(
	paymentRepo repository.PaymentRepository,
	registry PaymentRegistry,
	txManager repository.TxManager,
) *RefundPaymentUsecase {
	return &RefundPaymentUsecase{
		paymentRepo: paymentRepo,
		registry:    registry,
		txManager:   txManager,
	}
}

func (uc *RefundPaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *RefundPaymentUsecase {
	uc.uow = uow
		return uc
}

func (uc *RefundPaymentUsecase) WithOrderRepo(orderRepo repository.OrderRepository) *RefundPaymentUsecase {
	uc.orderRepo = orderRepo
	return uc
}

// reverseRejectedRefund may only be called when no cash-out was submitted or
// the provider definitively rejected it. Never call it for uncertain outcomes.
func (uc *RefundPaymentUsecase) reverseRejectedRefund(ctx context.Context, refund *entity.PaymentRefund, reason string) error {
	if err := uc.reverseRejectedRefundTx(ctx, refund, reason); err != nil {
		zerolog.Ctx(ctx).Error().Err(err).
			Str("refund_id", refund.ID.String()).
			Str("payment_id", refund.PaymentID.String()).
			Msg("CRITICAL: refund compensation unresolved; manual reconciliation required")

		// The compensation transaction has exited. The repository's terminal
		// status guard prevents overwriting a committed/terminal refund if a
		// commit outcome was ambiguous or another operation resolved it.
		cause := fmt.Errorf("refund reversal unresolved — manual reconciliation required: %w", err)
		if stErr := uc.paymentRepo.UpdatePaymentRefundStatus(ctx, refund.ID, refund.ShopID, refund.PaymentID, entity.PaymentRefundReconciliationRequired, cause.Error()); stErr != nil {
			zerolog.Ctx(ctx).Error().Err(stErr).Str("refund_id", refund.ID.String()).
				Msg("CRITICAL: failed to persist refund reconciliation requirement")
			return errors.Join(cause, fmt.Errorf("failed to flag refund for reconciliation: %w", stErr))
		}
		return cause
	}
	return nil
}

func (uc *RefundPaymentUsecase) reverseRejectedRefundTx(ctx context.Context, refund *entity.PaymentRefund, reason string) (err error) {
	if uc.uow != nil {
		return uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			if err := uc.paymentRepo.UpdatePaymentRefundStatus(txCtx, refund.ID, refund.ShopID, refund.PaymentID, entity.PaymentRefundFailed, reason); err != nil {
				return fmt.Errorf("claim refund failure for reversal: %w", err)
			}
			ok, err := uc.paymentRepo.ReverseRefundAmountAndRecompute(txCtx, refund.PaymentID, refund.AmountCents)
			if err != nil {
				return fmt.Errorf("reverse refund reservation: %w", err)
			}
			if !ok {
				return fmt.Errorf("reverse refund reservation affected no row")
			}
			return nil
		})
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund reversal transaction: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback refund reversal transaction: %w", rbErr))
		}
	}()

	txRepo := uc.paymentRepo.WithTX(tx)
	// Claim the individual refund row via its guarded status transition before
	// subtracting the reservation. A terminal row cannot be reversed twice.
	// Both operations roll back together if either fails.
	if err := txRepo.UpdatePaymentRefundStatus(ctx, refund.ID, refund.ShopID, refund.PaymentID, entity.PaymentRefundFailed, reason); err != nil {
		return fmt.Errorf("claim refund failure for reversal: %w", err)
	}
	ok, err := txRepo.ReverseRefundAmountAndRecompute(ctx, refund.PaymentID, refund.AmountCents)
	if err != nil {
		return fmt.Errorf("reverse refund reservation: %w", err)
	}
	if !ok {
		return fmt.Errorf("reverse refund reservation affected no row")
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund reversal: %w", err)
	}
	return nil
}


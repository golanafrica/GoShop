package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// CancelRefundRequest is an internal operation, not an HTTP entry point. It never calls a provider or changes payment amounts.
// Only an unsubmitted intent can be cancelled.
func (uc *RefundPaymentUsecase) CancelRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID) error {
	return uc.cancelRefundRequest(ctx, paymentID, refundID, nil)
}

// CancelRefundRequestByOwner is the management operation. The repository also
// verifies persisted ownership in the transaction before changing the row.
func (uc *RefundPaymentUsecase) CancelRefundRequestByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) error {
	if ownerID == uuid.Nil {
		return repository.ErrRefundOwnerRequired
	}
	return uc.cancelRefundRequest(ctx, paymentID, refundID, &ownerID)
}

func (uc *RefundPaymentUsecase) cancelRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID, ownerID *uuid.UUID) (err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return fmt.Errorf("multi-tenant: %w", err)
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil {
		return fmt.Errorf("invalid refund or payment id")
	}
	if uc.uow != nil {
		cancellation, ok := uc.paymentRepo.(repository.RefundRequestCancellationRepository)
		if !ok {
			return fmt.Errorf("refund cancellation repository unavailable")
		}
		return uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			return cancellation.CancelUnsubmittedRefundRequest(txCtx, paymentID, refundID, ownerID)
		})
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund cancellation: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback refund cancellation: %w", rbErr))
		}
	}()
	cancellation, ok := uc.paymentRepo.WithTX(tx).(repository.RefundRequestCancellationRepository)
	if !ok {
		return fmt.Errorf("refund cancellation repository unavailable")
	}
	if err := cancellation.CancelUnsubmittedRefundRequest(ctx, paymentID, refundID, ownerID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund cancellation: %w", err)
	}
	return nil
}

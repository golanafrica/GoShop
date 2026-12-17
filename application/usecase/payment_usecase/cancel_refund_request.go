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

// CancelRefundRequest is an internal operation for a future authorized
// management endpoint. It never calls a provider or changes payment amounts.
// Only an unsubmitted intent can be cancelled.
func (uc *RefundPaymentUsecase) CancelRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID) (err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return fmt.Errorf("multi-tenant: %w", err)
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil {
		return fmt.Errorf("invalid refund or payment id")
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
	if err := cancellation.CancelUnsubmittedRefundRequest(ctx, paymentID, refundID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund cancellation: %w", err)
	}
	return nil
}

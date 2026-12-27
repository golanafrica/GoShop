package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// RecordRefundSettlementRehearsal prepares all accounting effects atomically
// in an isolated sandbox record. No HTTP/worker/provider wiring is provided.
func (uc *RefundPaymentUsecase) RecordRefundSettlementRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (out *entity.RefundSettlementRehearsal, err error) {
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || batchID == uuid.Nil {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	if uc.uow != nil {
writer, ok := uc.paymentRepo.(repository.RefundSettlementRehearsalRepository)
if !ok {
return nil, repository.ErrRefundSettlementRehearsalReview
}
var rehearsal *entity.RefundSettlementRehearsal
if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
b, err := writer.RecordRefundSettlementRehearsal(txCtx, paymentID, refundID, batchID)
if err != nil {
return err
}
if b == nil || b.BatchID != batchID || b.RefundID != refundID || b.PaymentID != paymentID || b.ShopID != shop.ID ||
!b.SandboxOnly || b.SettlementAllowed || b.RetryAllowed || b.CommissionDeltaCents != 0 ||
b.WalletBalanceDeltaCents != b.WalletLedgerDeltaCents {
return repository.ErrRefundSettlementRehearsalReview
}
rehearsal = b
return nil
}); err != nil {
return nil, err
}
return rehearsal, nil
}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			out = nil
			err = errors.Join(err, fmt.Errorf("rollback refund settlement rehearsal: %w", rbErr))
		}
	}()
	writer, ok := uc.paymentRepo.WithTX(tx).(repository.RefundSettlementRehearsalRepository)
	if !ok {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	b, err := writer.RecordRefundSettlementRehearsal(ctx, paymentID, refundID, batchID)
	if err != nil {
		return nil, err
	}
	if b == nil || b.BatchID != batchID || b.RefundID != refundID || b.PaymentID != paymentID || b.ShopID != shop.ID ||
		!b.SandboxOnly || b.SettlementAllowed || b.RetryAllowed || b.CommissionDeltaCents != 0 ||
		b.WalletBalanceDeltaCents != b.WalletLedgerDeltaCents {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund settlement rehearsal; inspect durable batch: %w", err)
	}
	return b, nil
}

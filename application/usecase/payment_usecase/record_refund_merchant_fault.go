package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// Internal admin adjudication only. A future authenticated admin handler
// must obtain DecidedBy from the authenticated principal, never request JSON.
// This operation records a finding and a fee funding ceiling; it does not
// resolve the dispute, debit a ledger or issue a payout.
func (uc *RefundPaymentUsecase) RecordRefundMerchantFaultDecision(ctx context.Context, decision entity.RefundMerchantFaultDecision) (out *entity.RefundMerchantFaultDecision, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if decision.DecidedBy == uuid.Nil {
		return nil, repository.ErrRefundAdminRequired
	}
	if decision.RefundID == uuid.Nil || decision.PaymentID == uuid.Nil ||
		decision.DisputeID == uuid.Nil || decision.AmountCents <= 0 || decision.OutgoingFeeCap < 0 ||
		strings.TrimSpace(decision.Reason) == "" || len(decision.Reason) > 1000 ||
		strings.TrimSpace(decision.FeeBasis) == "" || len(decision.FeeBasis) > 1000 {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if uc.uow != nil {
		r, ok := uc.paymentRepo.(repository.RefundMerchantFaultRepository)
		if !ok {
			return nil, fmt.Errorf("refund fault repository unavailable")
		}
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := r.RecordRefundMerchantFaultDecision(txCtx, &decision)
			if err != nil {
				return err
			}
			if res == nil {
				return fmt.Errorf("missing refund fault decision")
			}
			out = res
			return nil
		}); err != nil {
			return nil, err
		}
		return out, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund fault decision: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			out = nil
			err = errors.Join(err, fmt.Errorf("rollback refund fault decision: %w", rbErr))
		}
	}()
	r, ok := uc.paymentRepo.WithTX(tx).(repository.RefundMerchantFaultRepository)
	if !ok {
		return nil, fmt.Errorf("refund fault repository unavailable")
	}
	out, err = r.RecordRefundMerchantFaultDecision(ctx, &decision)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("missing refund fault decision")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund fault decision: %w", err)
	}
	return out, nil
}

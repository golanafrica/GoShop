package disputeusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"Goshop/domain/repository"

	"github.com/google/uuid"
)

// Records only a full first refund for established merchant fault. Ambiguous
// liability and partial or historical refunds remain outside this operation.
func (uc *ResolveDisputeUsecase) AdjudicateMerchantFaultRefund(ctx context.Context, input repository.RefundDisputeAdjudicationInput) (out *repository.RefundDisputeAdjudication, err error) {
	if input.ActorID == uuid.Nil {
		return nil, repository.ErrRefundAdminRequired
	}
	if input.DisputeID == uuid.Nil || input.AmountCents <= 0 || input.AmountCents%100 != 0 ||
		input.OutgoingFeeCap < 0 || input.OutgoingFeeCap%100 != 0 ||
		strings.TrimSpace(input.Reason) == "" || len(input.Reason) > 1000 ||
		strings.TrimSpace(input.FeeBasis) == "" || len(input.FeeBasis) > 1000 {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if uc.paymentRepo == nil || (uc.uow == nil && uc.txManager == nil) {)
		return nil, fmt.Errorf("refund adjudication repository or transaction manager unavailable")
	}
	if uc.uow != nil {
		r, ok := uc.paymentRepo.(repository.RefundDisputeAdjudicationRepository)
		if !ok {
			return nil, fmt.Errorf("refund adjudication repository unavailable")
		}
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := r.AdjudicateRefundDispute(txCtx, input)
			if err != nil {
				return err
			}
			if res == nil {
				return fmt.Errorf("missing adjudication result")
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
		return nil, fmt.Errorf("begin refund adjudication: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			out = nil
			err = errors.Join(err, fmt.Errorf("rollback refund adjudication: %w", rbErr))
		}
	}()
	r, ok := uc.paymentRepo.WithTX(tx).(repository.RefundDisputeAdjudicationRepository)
	if !ok {
		return nil, fmt.Errorf("refund adjudication repository unavailable")
	}
	out, err = r.AdjudicateRefundDispute(ctx, input)
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("missing adjudication result")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund adjudication: %w", err)
	}
	return out, nil
}

func (uc *ResolveDisputeUsecase) GetMerchantFaultRefundAdjudication(ctx context.Context, disputeID, actorID uuid.UUID) (*repository.RefundDisputeAdjudication, error) {
	if actorID == uuid.Nil {
		return nil, repository.ErrRefundAdminRequired
	}
	r, ok := uc.paymentRepo.(repository.RefundDisputeAdjudicationRepository)
	if !ok {
		return nil, fmt.Errorf("refund adjudication repository unavailable")
	}
	return r.GetRefundDisputeAdjudication(ctx, disputeID, actorID)
}

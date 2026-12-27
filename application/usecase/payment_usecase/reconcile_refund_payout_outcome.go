package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// ReconcileRefundPayoutOutcome is a sandbox-only internal read/capture
// capability. No HTTP handler, webhook adapter, worker, financial settlement
// or real provider implementation invokes it. It never releases holds.
func (uc *RefundPaymentUsecase) ReconcileRefundPayoutOutcome(ctx context.Context, paymentID, refundID, claimID uuid.UUID, reader repository.RefundPayoutOutcomeReader) (out *entity.RefundPayoutOutcomeReview, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w",err)
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil || reader == nil {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundPayoutOutcomeRepository)
	if !ok {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	before, err := repo.LoadRefundPayoutOutcomeExpectation(ctx,paymentID,refundID,claimID)
	if err != nil {
		return nil,err
	}
	if before == nil || !before.Valid() {
		return nil,repository.ErrRefundPayoutOutcomeReview
	}
	started := time.Now().UTC()
	got, providerErr := reader.ReadRefundPayoutOutcome(ctx,*before)
	if ctx.Err() != nil {
		return nil,ctx.Err()
	}
	if providerErr != nil || got == nil || got.ObservedAt.Before(started.Add(-5*time.Second)) {
		return nil,repository.ErrRefundPayoutOutcomeReview
	}
	if before.ProviderPayoutID != "" && got.ProviderPayoutID != before.ProviderPayoutID {
		return nil,repository.ErrRefundPayoutOutcomeIdentityConflict
	}
	if !before.Matches(*got,time.Now().UTC()) {
		return nil,repository.ErrRefundPayoutOutcomeReview
	}
	if uc.uow != nil {
		writer, ok := uc.paymentRepo.(repository.RefundPayoutOutcomeRepository)
		if !ok {
			return nil, repository.ErrRefundPayoutOutcomeReview
		}
		var review *entity.RefundPayoutOutcomeReview
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := writer.RecordRefundPayoutOutcome(txCtx, *before, *got)
			if err != nil {
				return err
			}
			if res == nil || res.FactCount < 1 || res.SettlementAllowed || res.RetryAllowed {
				return repository.ErrRefundPayoutOutcomeReview
			}
			review = res
			return nil
		}); err != nil {
			return nil, err
		}
		return review, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil,fmt.Errorf("begin refund payout reconciliation: %w",err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr,sql.ErrTxDone) {
			out = nil
			err = errors.Join(err,fmt.Errorf("rollback refund payout reconciliation: %w",rbErr))
		}
	}()
	writer, ok := uc.paymentRepo.WithTX(tx).(repository.RefundPayoutOutcomeRepository)
	if !ok {
		return nil,repository.ErrRefundPayoutOutcomeReview
	}
	review, err := writer.RecordRefundPayoutOutcome(ctx,*before,*got)
	if err != nil {
		return nil,err
	}
	if review == nil || review.FactCount < 1 || review.SettlementAllowed || review.RetryAllowed {
		return nil,repository.ErrRefundPayoutOutcomeReview
	}
	if err := tx.Commit(); err != nil {
		return nil,fmt.Errorf("commit refund payout outcome; inspect durable evidence: %w",err)
	}
	return review,nil
}

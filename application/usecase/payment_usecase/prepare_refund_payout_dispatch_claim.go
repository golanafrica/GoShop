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

// Internal sandbox-only rehearsal. The guarantee reader has no live
// implementation. No provider call to submit a payout is possible.
func (uc *RefundPaymentUsecase) PrepareRefundPayoutDispatchClaimByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, reader repository.RefundPayoutGuaranteeReader) (*entity.RefundPayoutDispatchClaim, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || reader == nil {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundPayoutPreflightRepository)
	if !ok {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	before, err := repo.LoadRefundPayoutPreflightSnapshot(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if before == nil || !before.Valid(time.Now().UTC()) || before.Identity.Scope.Environment != "sandbox" {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	// No local transaction or row lock over the read.
	started := time.Now().UTC()
	g, providerErr := reader.ReadRefundPayoutGuarantees(ctx, *before)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if providerErr != nil || g == nil || g.ObservedAt.Before(started.Add(-5*time.Second)) ||
		!before.AssessProviderGuarantees(g, time.Now().UTC()).ProviderGuaranteesVerified {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	return uc.withRefundDispatchClaimTx(ctx, entity.RefundPayoutClaimPrepared, func(txCtx context.Context, w repository.RefundPayoutDispatchClaimRepository) (*entity.RefundPayoutDispatchClaim, error) {
		return w.CreateRefundPayoutDispatchClaim(txCtx, *before, ownerID, *g)
	})
}

// A future dispatcher would have to persist this uncertainty marker BEFORE
// attempting I/O. Currently this operation is internal and sandbox-only;
// it deliberately returns DispatchAllowed=false and never sends money.
func (uc *RefundPaymentUsecase) MarkRefundPayoutSubmissionUncertainByOwner(ctx context.Context, paymentID, refundID, claimID, ownerID uuid.UUID) (*entity.RefundPayoutDispatchClaim, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil || paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	return uc.withRefundDispatchClaimTx(ctx, entity.RefundPayoutClaimUncertain, func(txCtx context.Context, w repository.RefundPayoutDispatchClaimRepository) (*entity.RefundPayoutDispatchClaim, error) {
		return w.MarkRefundPayoutSubmissionUncertain(txCtx, paymentID, refundID, claimID, ownerID)
	})
}

func (uc *RefundPaymentUsecase) withRefundDispatchClaimTx(ctx context.Context, expected string, run func(context.Context, repository.RefundPayoutDispatchClaimRepository) (*entity.RefundPayoutDispatchClaim, error)) (out *entity.RefundPayoutDispatchClaim, err error) {
	if uc.uow != nil {
		w, ok := uc.paymentRepo.(repository.RefundPayoutDispatchClaimRepository)
		if !ok {
			return nil, repository.ErrRefundDispatchClaimReview
		}
		var claim *entity.RefundPayoutDispatchClaim
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := run(txCtx, w)
			if err != nil {
				return err
			}
			if res == nil || res.ID == uuid.Nil || res.Status != expected || res.DispatchAllowed {
				return repository.ErrRefundDispatchClaimReview
			}
			claim = res
			return nil
		}); err != nil {
			return nil, err
		}
		return claim, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund payout fence: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			out = nil
			err = errors.Join(err, fmt.Errorf("rollback refund payout fence: %w", rbErr))
		}
	}()
	w, ok := uc.paymentRepo.WithTX(tx).(repository.RefundPayoutDispatchClaimRepository)
	if !ok {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	claim, err := run(ctx, w)
	if err != nil {
		return nil, err
	}
	if claim == nil || claim.ID == uuid.Nil || claim.Status != expected || claim.DispatchAllowed {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	if err := tx.Commit(); err != nil {
		// Commit can be ambiguous: never return a usable claim, retry or
		// initiate compensation based on a failed acknowledgement.
		return nil, fmt.Errorf("commit refund payout fence; inspect durable state: %w", err)
	}
	return claim, nil
}

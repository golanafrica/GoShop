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

// PrepareRefundPayoutIdentityByOwner is internal only. The scope must be
// provided by trusted service configuration. No HTTP route, scheduler,
// provider request, fee approval, or payment status transition is enabled.
func (uc *RefundPaymentUsecase) PrepareRefundPayoutIdentityByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, scope entity.RefundPayoutScope) (identity *entity.RefundPayoutIdentity, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil {
		return nil, repository.ErrRefundPayoutIdentityReview
	}
	if err := scope.Validate(); err != nil {
		return nil, fmt.Errorf("%w: invalid scope", repository.ErrRefundPayoutIdentityReview)
	}
	if uc.uow != nil {
		repo, ok := uc.paymentRepo.(repository.RefundPayoutIdentityRepository)
		if !ok {
			return nil, fmt.Errorf("refund payout identity repository unavailable")
		}
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := repo.PrepareRefundPayoutIdentity(txCtx, paymentID, refundID, ownerID, scope)
			if err != nil {
				return err
			}
			if res == nil {
				return fmt.Errorf("missing refund payout identity")
			}
			identity = res
			return nil
		}); err != nil {
			return nil, err
		}
		return identity, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund payout identity: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			identity = nil
			err = errors.Join(err, fmt.Errorf("rollback refund payout identity: %w", rbErr))
		}
	}()
	repo, ok := uc.paymentRepo.WithTX(tx).(repository.RefundPayoutIdentityRepository)
	if !ok {
		return nil, fmt.Errorf("refund payout identity repository unavailable")
	}
	identity, err = repo.PrepareRefundPayoutIdentity(ctx, paymentID, refundID, ownerID, scope)
	if err != nil {
		return nil, err
	}
	if identity == nil {
		return nil, fmt.Errorf("missing refund payout identity")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund payout identity: %w", err)
	}
	return identity, nil
}

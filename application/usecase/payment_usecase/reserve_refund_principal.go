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

// ReserveRefundPrincipalByOwner is an internal, unexposed preparation step.
// It never calls a provider, settles a refund, debits balance or authorizes
// dispatch. Only a first matched held/disputed or fully released escrow refund with an explicit merchant-fault finding is eligible.
func (uc *RefundPaymentUsecase) ReserveRefundPrincipalByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (reservation *entity.RefundPrincipalReservation, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil {
		return nil, repository.ErrRefundRequestConflict
	}
	if uc.uow != nil {
		repo, ok := uc.paymentRepo.(repository.RefundPrincipalReservationRepository)
		if !ok {
			return nil, fmt.Errorf("refund principal reservation repository unavailable")
		}
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := repo.ReserveRefundPrincipal(txCtx, paymentID, refundID, ownerID)
			if err != nil {
				return err
			}
			if res == nil {
				return fmt.Errorf("missing refund principal reservation")
			}
			reservation = res
			return nil
		}); err != nil {
			return nil, err
		}
		return reservation, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund principal reservation: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			reservation = nil
			err = errors.Join(err, fmt.Errorf("rollback refund principal reservation: %w", rbErr))
		}
	}()
	repo, ok := uc.paymentRepo.WithTX(tx).(repository.RefundPrincipalReservationRepository)
	if !ok {
		return nil, fmt.Errorf("refund principal reservation repository unavailable")
	}
	reservation, err = repo.ReserveRefundPrincipal(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if reservation == nil {
		return nil, fmt.Errorf("missing refund principal reservation")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund principal reservation: %w", err)
	}
	return reservation, nil
}

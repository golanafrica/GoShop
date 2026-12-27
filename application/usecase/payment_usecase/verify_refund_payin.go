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

// VerifyRefundPayinByOwner observes the original incoming payment using a
// trusted read-only PSP reader, then records the normalized proof and fresh
// observation under database locks. Never hold DB locks across network I/O.
// There is still no payout permission or change to the refund state.
func (uc *RefundPaymentUsecase) VerifyRefundPayinByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, reader repository.RefundPayinEvidenceReader) (out *entity.RefundPayinEvidence, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if reader == nil || paymentID == uuid.Nil || refundID == uuid.Nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundPayinVerificationRepository)
	if !ok {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	before, err := repo.LoadRefundPayinExpectation(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if before == nil || before.Validate() != nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	started := time.Now().UTC()
	got, err := reader.VerifyPayin(ctx, *before)
	if err != nil {
		return nil, err
	}
	if got == nil || before.ValidateObservation(*got, time.Now().UTC()) != nil ||
		got.ObservedAt.Before(started.Add(-5*time.Second)) {
		return nil, repository.ErrRefundPayinEvidenceReview
	}

	if uc.uow != nil {
		writer, ok := uc.paymentRepo.(repository.RefundPayinEvidenceRepository)
		if !ok {
			return nil, repository.ErrRefundPayinEvidenceReview
		}
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			res, err := writer.RecordRefundPayinEvidence(txCtx, *before, ownerID, *got)
			if err != nil {
				return err
			}
			if res == nil || res.RecordedAt.IsZero() {
				return fmt.Errorf("missing durable refund pay-in observation")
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
		return nil, fmt.Errorf("begin refund pay-in capture: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			out = nil
			err = errors.Join(err, fmt.Errorf("rollback refund pay-in capture: %w", rbErr))
		}
	}()
	writer, ok := uc.paymentRepo.WithTX(tx).(repository.RefundPayinEvidenceRepository)
	if !ok {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	out, err = writer.RecordRefundPayinEvidence(ctx, *before, ownerID, *got)
	if err != nil {
		return nil, err
	}
	if out == nil || out.RecordedAt.IsZero() {
		return nil, fmt.Errorf("missing durable refund pay-in observation")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund pay-in capture: %w", err)
	}
	return out, nil
}

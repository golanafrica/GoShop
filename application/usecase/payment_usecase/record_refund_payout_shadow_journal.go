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

// RecordRefundPayoutShadowJournal records a sandbox-only accounting rehearsal.
// A separate authenticated movement reader is required, and none is wired
// into HTTP, webhooks, workers or any real provider adapter.
func (uc *RefundPaymentUsecase) RecordRefundPayoutShadowJournal(ctx context.Context, paymentID, refundID, claimID uuid.UUID, kind string, reader repository.RefundShadowTreasuryReader) (out *entity.RefundShadowJournalBatch, err error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w",err)
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil || reader == nil {
		return nil, repository.ErrRefundShadowJournalReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundShadowJournalRepository)
	if !ok {
		return nil, repository.ErrRefundShadowJournalReview
	}
	before, err := repo.LoadRefundShadowJournalExpectation(ctx,paymentID,refundID,claimID,kind)
	if err != nil {
		return nil,err
	}
	if before == nil || !before.Valid() {
		return nil,repository.ErrRefundShadowJournalReview
	}
	started := time.Now().UTC()
	proof, providerErr := reader.ReadRefundShadowTreasuryMovement(ctx,*before)
	if ctx.Err() != nil {
		return nil,ctx.Err()
	}
	if providerErr != nil || proof == nil || proof.ObservedAt.Before(started.Add(-5*time.Second)) || !before.Matches(*proof,time.Now().UTC()) {
		return nil,repository.ErrRefundShadowJournalReview
	}
	if uc.uow != nil {
writer, ok := uc.paymentRepo.(repository.RefundShadowJournalRepository)
if !ok {
return nil, repository.ErrRefundShadowJournalReview
}
var batch *entity.RefundShadowJournalBatch
if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
b, err := writer.RecordRefundShadowJournalBatch(txCtx, *before, *proof)
if err != nil {
return err
}
if b == nil || b.ID == uuid.Nil || b.RefundID != refundID || b.PaymentID != paymentID || b.ShopID != before.ShopID ||
b.Kind != kind || b.ReversesBatchID != before.ReversesBatchID || b.TreasuryAmountCents != before.TreasuryAmountCents ||
!b.SandboxOnly || b.SettlementAllowed || b.RetryAllowed {
return repository.ErrRefundShadowJournalReview
}
batch = b
return nil
}); err != nil {
return nil, err
}
return batch, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil,fmt.Errorf("begin refund shadow journal: %w",err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr,sql.ErrTxDone) {
			out = nil
			err = errors.Join(err,fmt.Errorf("rollback refund shadow journal: %w",rbErr))
		}
	}()
	writer, ok := uc.paymentRepo.WithTX(tx).(repository.RefundShadowJournalRepository)
	if !ok {
		return nil,repository.ErrRefundShadowJournalReview
	}
	b, err := writer.RecordRefundShadowJournalBatch(ctx,*before,*proof)
	if err != nil {
		return nil,err
	}
	if b == nil || b.ID == uuid.Nil || b.RefundID != refundID || b.PaymentID != paymentID || b.ShopID != before.ShopID ||
		b.Kind != kind || b.ReversesBatchID != before.ReversesBatchID || b.TreasuryAmountCents != before.TreasuryAmountCents ||
		!b.SandboxOnly || b.SettlementAllowed || b.RetryAllowed {
		return nil,repository.ErrRefundShadowJournalReview
	}
	if err := tx.Commit(); err != nil {
		return nil,fmt.Errorf("commit refund shadow journal; inspect durable evidence: %w",err)
	}
	return b,nil
}

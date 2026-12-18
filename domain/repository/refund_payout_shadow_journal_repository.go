package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundShadowJournalReview = errors.New("refund shadow journal requires reconciliation")
var ErrRefundShadowJournalExists = errors.New("refund shadow journal batch already recorded")
var ErrRefundShadowMovementConflict = errors.New("refund shadow treasury movement already bound or conflicting")

// Internal trusted-read abstraction; there is deliberately no real adapter.
type RefundShadowTreasuryReader interface {
	ReadRefundShadowTreasuryMovement(context.Context, entity.RefundShadowJournalExpectation) (*entity.RefundShadowTreasuryEvidence, error)
}

type RefundShadowJournalRepository interface {
	LoadRefundShadowJournalExpectation(ctx context.Context, paymentID, refundID, claimID uuid.UUID, kind string) (*entity.RefundShadowJournalExpectation, error)
	RecordRefundShadowJournalBatch(ctx context.Context, before entity.RefundShadowJournalExpectation, proof entity.RefundShadowTreasuryEvidence) (*entity.RefundShadowJournalBatch, error)
}

package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundPayoutOutcomeReview = errors.New("refund payout outcome requires reconciliation")
var ErrRefundPayoutOutcomeIdentityConflict = errors.New("refund payout outcome identity conflicts with durable binding")

// No production adapter exists. The reader must independently authenticate
// and correlate the exact outgoing payout, not merely echo the expectation.
type RefundPayoutOutcomeReader interface {
	ReadRefundPayoutOutcome(context.Context, entity.RefundPayoutOutcomeExpectation) (*entity.RefundPayoutOutcomeObservation, error)
}

type RefundPayoutOutcomeRepository interface {
	LoadRefundPayoutOutcomeExpectation(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundPayoutOutcomeExpectation, error)
	RecordRefundPayoutOutcome(ctx context.Context, before entity.RefundPayoutOutcomeExpectation, got entity.RefundPayoutOutcomeObservation) (*entity.RefundPayoutOutcomeReview, error)
}

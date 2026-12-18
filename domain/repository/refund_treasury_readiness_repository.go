package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundTreasuryReadinessReview = errors.New("refund treasury readiness requires manual review")

type RefundTreasuryReadinessRepository interface {
	LoadRefundSettlementReadiness(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundSettlementReadiness,error)
}

// Future independent authenticated read-only statement capability. No real
// reader/adaptor is currently wired and no merchant input is accepted.
type RefundTreasuryStatementReader interface {
	ReadRefundTreasuryStatement(ctx context.Context, query entity.RefundTreasuryStatementQuery) (*entity.RefundTreasuryStatement,error)
}

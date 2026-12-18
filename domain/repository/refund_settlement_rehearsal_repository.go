package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundSettlementRehearsalReview = errors.New("refund settlement rehearsal requires manual review")

type RefundSettlementRehearsalRepository interface {
	RecordRefundSettlementRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundSettlementRehearsal, error)
}

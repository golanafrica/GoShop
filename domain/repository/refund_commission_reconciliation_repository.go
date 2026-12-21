package repository

import (
	"context"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

// RefundCommissionReconciliationReader provides an internal tenant-scoped diagnostic.
type RefundCommissionReconciliationReader interface {
	LoadRefundCommissionReconciliation(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundCommissionReconciliation, error)
}

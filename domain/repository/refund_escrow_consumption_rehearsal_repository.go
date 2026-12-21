package repository

import (
	"context"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

// RefundEscrowConsumptionRehearsalReader exposes historical diagnostics only.
type RefundEscrowConsumptionRehearsalReader interface {
	LoadRefundEscrowConsumptionRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundEscrowConsumptionRehearsal, error)
}

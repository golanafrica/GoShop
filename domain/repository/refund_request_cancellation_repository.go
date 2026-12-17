package repository

import (
	"context"

	"github.com/google/uuid"
)

// RefundRequestCancellationRepository is a separate capability: legacy status
// updates must not transition new requests. The implementation requires a
// transaction and tenant context.
type RefundRequestCancellationRepository interface {
	CancelUnsubmittedRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID, ownerID *uuid.UUID) error
}

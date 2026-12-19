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

// RefundRequestOwnerAuthorizer locks the active persisted owner in the same
// transaction as a public refund request. It must fail closed on missing
// ownership, missing tenant context or missing transaction.
type RefundRequestOwnerAuthorizer interface {
	LockRefundRequestOwner(ctx context.Context, ownerID uuid.UUID) error
}

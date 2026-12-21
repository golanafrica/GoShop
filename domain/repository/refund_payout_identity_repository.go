package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundPayoutIdentityReview = errors.New("refund payout identity requires review")
var ErrRefundPayoutIdentityConflict = errors.New("refund payout identity conflict")

// Separate internal capability. No generic payment repository or provider
// interface can create or mutate an outbound identity.
type RefundPayoutIdentityRepository interface {
	PrepareRefundPayoutIdentity(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, scope entity.RefundPayoutScope) (*entity.RefundPayoutIdentity, error)
}

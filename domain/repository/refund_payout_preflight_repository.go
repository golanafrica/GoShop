package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundPayoutPreflightReview = errors.New("refund payout preflight requires review")

type RefundPayoutPreflightRepository interface {
	LoadRefundPayoutPreflightSnapshot(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPayoutPreflightSnapshot, error)
}

// Only a trusted internal adapter can supply normalized guarantees. Do not
// implement this from ordinary payout POST, a balance read, or an admin form.
// The documented YengaPay API does not currently establish these guarantees.
type RefundPayoutGuaranteeReader interface {
	ReadRefundPayoutGuarantees(ctx context.Context, expected entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error)
}

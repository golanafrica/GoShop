package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundExternalReview = errors.New("refund external evidence requires manual review")

// Separate optional internal diagnostics from the financial repository
// contract. No API or settlement code can obtain approval from this port.
type RefundExternalReviewRepository interface {
	LoadRefundExternalReviewInventory(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundExternalReviewInventory, error)
	RecordRefundReviewEvidence(ctx context.Context, paymentID, refundID, claimID uuid.UUID, s entity.RefundReviewEvidenceSubmission) (*entity.RefundReviewEvidenceReceipt, error)
}

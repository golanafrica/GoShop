package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundPayinEvidenceReview = errors.New("original refund pay-in evidence requires review")
var ErrRefundPayinEvidenceUnavailable = errors.New("original refund pay-in evidence unavailable")

// Separate capabilities keep the ordinary payment provider/status interface
// from accidentally substituting a permissive payment-intent lookup.
type RefundPayinVerificationRepository interface {
	LoadRefundPayinExpectation(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPayinExpectation, error)
}

// Internal transaction-only writer. Call after the trusted provider read;
// the database revalidates the expectation and funds before recording.
type RefundPayinEvidenceRepository interface {
	RecordRefundPayinEvidence(ctx context.Context, expected entity.RefundPayinExpectation, ownerID uuid.UUID, evidence entity.RefundPayinEvidence) (*entity.RefundPayinEvidence, error)
}

type RefundPayinEvidenceReader interface {
	VerifyPayin(ctx context.Context, expected entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error)
}

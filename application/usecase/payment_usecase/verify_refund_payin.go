package paymentusecase

import (
	"context"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// VerifyRefundPayinByOwner observes the original incoming payment using a
// trusted read-only PSP reader. This is internal and intentionally neither
// holds DB locks across the network nor returns any dispatch permission.
// A second snapshot catches local cancellation or mutation during the read.
func (uc *RefundPaymentUsecase) VerifyRefundPayinByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, reader repository.RefundPayinEvidenceReader) (*entity.RefundPayinEvidence, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if reader == nil || paymentID == uuid.Nil || refundID == uuid.Nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundPayinVerificationRepository)
	if !ok {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	before, err := repo.LoadRefundPayinExpectation(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if before == nil || before.Validate() != nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	got, err := reader.VerifyPayin(ctx, *before)
	if err != nil {
		return nil, err
	}
	if got == nil || got.PaymentID != paymentID || got.RefundID != refundID ||
		got.GrossCents != before.GrossCents || got.FeesCents != before.OriginalFeesCents ||
		got.NetCents != before.GrossCents-before.OriginalFeesCents ||
		got.Environment != before.Identity.Scope.Environment ||
		got.OrganizationID != before.Identity.Scope.OrganizationID ||
		got.PayinProjectID == "" || got.PayinProjectID == before.Identity.Scope.ProjectID ||
		!entity.ValidOriginalRefundPayinRef(got.TransactionID) || !entity.ValidOriginalRefundPayinRef(got.PaymentIntentID) ||
		(got.TransactionID != before.Identity.OriginalPayinRef && got.PaymentIntentID != before.Identity.OriginalPayinRef) ||
		got.ObservedAt.IsZero() {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	after, err := repo.LoadRefundPayinExpectation(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if after == nil || *before != *after {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	return got, nil
}

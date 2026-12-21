package paymentusecase

import (
	"context"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// InspectRefundExternalReview is an internal, tenant-scoped inventory only.
func (uc *RefundPaymentUsecase) InspectRefundExternalReview(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundExternalReviewInventory, error) {
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	repo, ok := uc.paymentRepo.(repository.RefundExternalReviewRepository)
	if !ok || paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil {
		return nil, repository.ErrRefundExternalReview
	}
	x, err := repo.LoadRefundExternalReviewInventory(ctx, paymentID, refundID, claimID)
	if err != nil {
		return nil, err
	}
	if x == nil || !x.Safe() || x.ShopID != shop.ID || x.PaymentID != paymentID || x.RefundID != refundID || x.ClaimID != claimID {
		return nil, repository.ErrRefundExternalReview
	}
	return x, nil
}

// RecordUnverifiedRefundEvidence does NOT authenticate the document or
// collector. No route, scheduled job or production integration invokes it.
// A future authenticated privileged workflow must enforce actor authorization
// and external artifact verification separately. Never call settlement here.
func (uc *RefundPaymentUsecase) RecordUnverifiedRefundEvidence(ctx context.Context, paymentID, refundID, claimID uuid.UUID, s entity.RefundReviewEvidenceSubmission) (*entity.RefundReviewEvidenceReceipt, error) {
	if !s.Valid() {
		return nil, repository.ErrRefundExternalReview
	}
	x, err := uc.InspectRefundExternalReview(ctx, paymentID, refundID, claimID)
	if err != nil {
		return nil, err
	}
	if x.SnapshotSHA256 != s.ExpectedSnapshotSHA256 || s.CollectedAt.Before(x.EvidenceCutoff) {
		return nil, repository.ErrRefundExternalReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundExternalReviewRepository)
	if !ok {
		return nil, repository.ErrRefundExternalReview
	}
	return repo.RecordRefundReviewEvidence(ctx, paymentID, refundID, claimID, s)
}

package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundFinancialReviewForbidden = errors.New("refund financial review forbidden")
var ErrRefundFinancialReviewConflict = errors.New("refund financial review requires fresh evidence or independent review")

type RefundFinancialReviewRepository interface {
	RecordRefundArchiveProvenance(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, evidenceID uuid.UUID, input entity.RefundArchiveSubmission) (*entity.RefundArchiveProvenance,error)
	LoadRefundArchiveProvenance(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, evidenceID,attestationID uuid.UUID) (*entity.RefundArchiveProvenance,error)
	IssueRefundFinancialStepUp(ctx context.Context, shop uuid.UUID, actor entity.RefundFinancialReviewActor, purpose, code string) (*entity.RefundFinancialStepUp,error)
	LoadRefundFinancialGrant(ctx context.Context, shop,target uuid.UUID, actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialGrantStatus,error)
	ChangeRefundFinancialGrant(ctx context.Context, shop,target uuid.UUID, actor entity.RefundFinancialReviewActor, input entity.RefundFinancialGrantInput) (int64,error)
	LoadRefundFinancialReview(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialReviewStatus,error)
	ListRefundFinancialReviewDocuments(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, limit, offset int) ([]entity.RefundFinancialReviewDocument,error)
	CollectRefundFinancialEvidence(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, input entity.RefundFinancialEvidenceInput) (uuid.UUID,error)
	DecideRefundFinancialEvidence(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, evidenceID uuid.UUID, decision entity.RefundFinancialReviewDecision) (uuid.UUID,error)
}

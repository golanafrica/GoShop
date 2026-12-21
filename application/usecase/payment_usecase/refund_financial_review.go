package paymentusecase

import (
	"context"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
)

// A dedicated port: nothing in this workflow can move money.
type RefundFinancialReviewUsecase struct { repo repository.RefundFinancialReviewRepository }

func NewRefundFinancialReviewUsecase(repo repository.RefundFinancialReviewRepository) *RefundFinancialReviewUsecase {
	return &RefundFinancialReviewUsecase{repo:repo}
}

func (uc *RefundFinancialReviewUsecase) guard(scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor) error {
	if uc.repo == nil || !scope.Valid() || !actor.StepUpValid() {
		return repository.ErrRefundFinancialReviewForbidden
	}
	return nil
}

func (uc *RefundFinancialReviewUsecase) Inspect(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialReviewStatus,error) {
	if err := uc.guard(scope,actor); err != nil { return nil,err }
	x,err := uc.repo.LoadRefundFinancialReview(ctx,scope,actor)
	if err != nil { return nil,err }
	if x == nil || !x.Safe(scope) { return nil,repository.ErrRefundFinancialReviewConflict }
	return x,nil
}

func (uc *RefundFinancialReviewUsecase) ListDocuments(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, limit, offset int) ([]entity.RefundFinancialReviewDocument,error) {
	if err := uc.guard(scope,actor); err != nil { return nil,err }
	if limit < 1 || limit > 100 || offset < 0 || offset > 100000 { return nil,repository.ErrRefundFinancialReviewConflict }
	docs,err := uc.repo.ListRefundFinancialReviewDocuments(ctx,scope,actor,limit,offset)
	if err != nil { return nil,err }
	for _,d := range docs { if !d.Safe() { return nil,repository.ErrRefundFinancialReviewConflict } }
	return docs,nil
}

func (uc *RefundFinancialReviewUsecase) Collect(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, input entity.RefundFinancialEvidenceInput) (uuid.UUID,error) {
	if err := uc.guard(scope,actor); err != nil { return uuid.Nil,err }
	if !input.Valid() { return uuid.Nil,repository.ErrRefundFinancialReviewConflict }
	return uc.repo.CollectRefundFinancialEvidence(ctx,scope,actor,input)
}

func (uc *RefundFinancialReviewUsecase) Decide(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, evidenceID uuid.UUID, decision entity.RefundFinancialReviewDecision) (uuid.UUID,error) {
	if err := uc.guard(scope,actor); err != nil { return uuid.Nil,err }
	if evidenceID == uuid.Nil || !decision.Valid() { return uuid.Nil,repository.ErrRefundFinancialReviewConflict }
	return uc.repo.DecideRefundFinancialEvidence(ctx,scope,actor,evidenceID,decision)
}

func (uc *RefundFinancialReviewUsecase) IssueStepUp(ctx context.Context, shop uuid.UUID, actor entity.RefundFinancialReviewActor, purpose,code string) (*entity.RefundFinancialStepUp,error) {
	if uc.repo==nil || shop==uuid.Nil || !actor.Valid() || !entity.ValidRefundFinancialStepUpPurpose(purpose) ||
		!entity.ValidRefundFinancialTOTPCode(code) { return nil,repository.ErrRefundFinancialReviewForbidden }
	return uc.repo.IssueRefundFinancialStepUp(ctx,shop,actor,purpose,code)
}

func (uc *RefundFinancialReviewUsecase) Grant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialGrantStatus,error) {
	if uc.repo==nil || shop==uuid.Nil || target==uuid.Nil || !actor.StepUpValid() { return nil,repository.ErrRefundFinancialReviewForbidden }
	return uc.repo.LoadRefundFinancialGrant(ctx,shop,target,actor)
}

func (uc *RefundFinancialReviewUsecase) ChangeGrant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor,input entity.RefundFinancialGrantInput) (int64,error) {
	if uc.repo==nil || shop==uuid.Nil || target==uuid.Nil || !actor.StepUpValid() || target==actor.UserID { return 0,repository.ErrRefundFinancialReviewForbidden }
	if !input.Valid() { return 0,repository.ErrRefundFinancialReviewConflict }
	return uc.repo.ChangeRefundFinancialGrant(ctx,shop,target,actor,input)
}

func (uc *RefundFinancialReviewUsecase) VerifyArchive(ctx context.Context,scope entity.RefundFinancialReviewScope,actor entity.RefundFinancialReviewActor,evidenceID uuid.UUID,input entity.RefundArchiveSubmission) (*entity.RefundArchiveProvenance,error) {
	if err:=uc.guard(scope,actor);err!=nil { return nil,err }
	if evidenceID==uuid.Nil || !input.Valid() { return nil,repository.ErrRefundFinancialReviewConflict }
	result,err:=uc.repo.RecordRefundArchiveProvenance(ctx,scope,actor,evidenceID,input)
	if err!=nil { return nil,err }
	if result==nil || !result.Safe(evidenceID) || result.AttestationID!=input.AttestationID || result.KeyID!=input.KeyID ||
		!result.ArchiveProvenanceCurrent { return nil,repository.ErrRefundFinancialReviewConflict }
	return result,nil
}

func (uc *RefundFinancialReviewUsecase) ArchiveProvenance(ctx context.Context,scope entity.RefundFinancialReviewScope,actor entity.RefundFinancialReviewActor,evidenceID,attestationID uuid.UUID) (*entity.RefundArchiveProvenance,error) {
	if err:=uc.guard(scope,actor);err!=nil { return nil,err }
	if evidenceID==uuid.Nil || attestationID==uuid.Nil { return nil,repository.ErrRefundFinancialReviewConflict }
	result,err:=uc.repo.LoadRefundArchiveProvenance(ctx,scope,actor,evidenceID,attestationID)
	if err!=nil { return nil,err }
	if result==nil || !result.Safe(evidenceID) || result.AttestationID!=attestationID { return nil,repository.ErrRefundFinancialReviewConflict }
	return result,nil
}

package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

type RefundFinancialReviewPostgres struct { db *sql.DB }

func NewRefundFinancialReviewPostgres(db *sql.DB) *RefundFinancialReviewPostgres {
	return &RefundFinancialReviewPostgres{db:db}
}

var _ repository.RefundFinancialReviewRepository = (*RefundFinancialReviewPostgres)(nil)

func refundFinancialReviewError(err error) error {
	if errors.Is(err,sql.ErrNoRows) { return repository.ErrRefundFinancialReviewConflict }
	var p *pq.Error
	if errors.As(err,&p) {
		switch string(p.Code) {
		case "42501":
			return repository.ErrRefundFinancialReviewForbidden
		case "23505","23514","23503","55P03","40001","40P01":
			return repository.ErrRefundFinancialReviewConflict
		}
	}
	// No SQL parameter, token digest or provider document in the HTTP response.
	return fmt.Errorf("refund financial review database operation: %w",err)
}

func (r *RefundFinancialReviewPostgres) LoadRefundFinancialReview(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialReviewStatus,error) {
	var x entity.RefundFinancialReviewStatus
	// Explicit authorization is checked even when the dossier does not exist.
	tx,err:=r.db.BeginTx(ctx,nil)
	if err != nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _ = tx.Rollback() }()
	var sid uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT public.authorize_refund_financial_review($1,$2,$3,$4,$5,'read')`,scope.ShopID,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&sid)
	if err != nil { return nil,refundFinancialReviewError(err) }
	err = tx.QueryRowContext(ctx,`
		SELECT v.shop_id,v.payment_id,v.refund_id,v.claim_id,v.snapshot_sha256,v.current_records,v.historical_records,
		       v.authenticated_records,v.reviewed_records,v.rejected_records,v.documentary_review_complete,
		       v.sandbox_only,v.manual_review_required,v.evidence_authenticated,v.provider_treasury_verified,
		       v.provider_finality_verified,v.actual_fees_verified,v.customer_credit_verified,v.exclusive_liquidity_verified,
		       v.dispatch_allowed,v.settlement_allowed,v.retry_allowed,v.release_allowed,v.commission_credit_allowed
		FROM public.refund_financial_review_status v
		WHERE v.shop_id=$1 AND v.payment_id=$2 AND v.refund_id=$3 AND v.claim_id=$4
	`,scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID).Scan(
		&x.ShopID,&x.PaymentID,&x.RefundID,&x.ClaimID,&x.SnapshotSHA256,&x.CurrentRecords,&x.HistoricalRecords,
		&x.AuthenticatedIntakes,&x.DoubleReviewedRecords,&x.RejectedRecords,&x.DocumentaryReviewComplete,
		&x.SandboxOnly,&x.ManualReviewRequired,&x.EvidenceAuthenticated,&x.ProviderTreasuryVerified,&x.ProviderFinalityVerified,
		&x.ActualFeesVerified,&x.CustomerCreditVerified,&x.ExclusiveLiquidityVerified,&x.DispatchAllowed,&x.SettlementAllowed,
		&x.RetryAllowed,&x.ReleaseAllowed,&x.CommissionCreditAllowed)
	if err != nil { return nil,refundFinancialReviewError(err) }
	if !x.Safe(scope) { return nil,repository.ErrRefundFinancialReviewConflict }
	if err=tx.Commit();err != nil { return nil,refundFinancialReviewError(err) }
	return &x,nil
}

func (r *RefundFinancialReviewPostgres) ListRefundFinancialReviewDocuments(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, limit,offset int) ([]entity.RefundFinancialReviewDocument,error) {
	// Explicit auth query in one transaction even for an empty result page.
	tx,err := r.db.BeginTx(ctx,nil)
	if err != nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _ = tx.Rollback() }()
	var sid uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT public.authorize_refund_financial_review($1,$2,$3,$4,$5,'read')`,scope.ShopID,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&sid)
	if err != nil { return nil,refundFinancialReviewError(err) }
	rows,err:=tx.QueryContext(ctx,`
		SELECT evidence_id,kind,archive_ref,artifact_sha256,local_snapshot_sha256,collected_at,current_snapshot,
		       authenticated_intake,acceptances,rejections,document_reviewed
		FROM public.refund_financial_review_documents WHERE shop_id=$1 AND payment_id=$2 AND refund_id=$3 AND claim_id=$4
		ORDER BY recorded_at,evidence_id LIMIT $5 OFFSET $6
	`,scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID,limit,offset)
	if err != nil { return nil,refundFinancialReviewError(err) }
	defer rows.Close()
	out:=make([]entity.RefundFinancialReviewDocument,0)
	for rows.Next() {
		var d entity.RefundFinancialReviewDocument
		if err=rows.Scan(&d.EvidenceID,&d.Kind,&d.ArchiveRef,&d.ArtifactSHA256,&d.SnapshotSHA256,&d.CollectedAt,
			&d.CurrentSnapshot,&d.AuthenticatedIntake,&d.Acceptances,&d.Rejections,&d.DocumentReviewed);err != nil {
			return nil,refundFinancialReviewError(err)
		}
		if !d.Safe() { return nil,repository.ErrRefundFinancialReviewConflict }
		out=append(out,d)
	}
	if err=rows.Err();err != nil { return nil,refundFinancialReviewError(err) }
	if err=rows.Close();err != nil { return nil,refundFinancialReviewError(err) }
	if err=tx.Commit();err != nil { return nil,refundFinancialReviewError(err) }
	return out,nil
}

func (r *RefundFinancialReviewPostgres) CollectRefundFinancialEvidence(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, i entity.RefundFinancialEvidenceInput) (uuid.UUID,error) {
	var id uuid.UUID
	err:=r.db.QueryRowContext(ctx,`SELECT public.collect_refund_financial_evidence($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest,
		string(i.Kind),i.ArchiveRef,i.ArtifactSHA256,i.ExpectedSnapshotSHA256,i.CollectedAt).Scan(&id)
	if err != nil { return uuid.Nil,refundFinancialReviewError(err) }
	return id,nil
}

func (r *RefundFinancialReviewPostgres) DecideRefundFinancialEvidence(ctx context.Context, scope entity.RefundFinancialReviewScope, actor entity.RefundFinancialReviewActor, evidenceID uuid.UUID, d entity.RefundFinancialReviewDecision) (uuid.UUID,error) {
	var id uuid.UUID
	err:=r.db.QueryRowContext(ctx,`SELECT public.decide_refund_financial_evidence($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID,evidenceID,actor.UserID.String(),actor.SessionID,
		actor.TokenDigest,actor.StepUpDigest,d.ExpectedSnapshotSHA256,d.Action,d.ReasonCode).Scan(&id)
	if err != nil { return uuid.Nil,refundFinancialReviewError(err) }
	return id,nil
}

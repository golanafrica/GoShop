package payment

import (
	"context"
	"database/sql"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
)

type archiveVerificationContext struct {
	manifest entity.RefundArchiveManifest
	collector uuid.UUID
	collectedAt time.Time
	current,strongIntake bool
	publicKey []byte
	validFrom,validUntil,registeredAt time.Time
	revokedAt sql.NullTime
}

// The signed fields come from immutable DB evidence and a scoped trust key,
// never from caller-supplied scope aliases or a caller-supplied public key.
func loadArchiveVerificationContext(ctx context.Context,tx *sql.Tx,scope entity.RefundFinancialReviewScope,evidenceID,keyID uuid.UUID) (*archiveVerificationContext,error) {
	x:=archiveVerificationContext{manifest:entity.RefundArchiveManifest{Scope:scope,EvidenceID:evidenceID,KeyID:keyID}}
	err:=tx.QueryRowContext(ctx,`
		SELECT e.archive_ref,e.kind,e.artifact_sha256,e.local_snapshot_sha256,e.declared_collector_id,e.collected_at,
			d.current_snapshot,EXISTS(SELECT 1 FROM refund_financial_review_events a WHERE a.evidence_id=e.id
				AND a.action='collected' AND a.actor_id=e.declared_collector_id::text AND a.snapshot_sha256=e.local_snapshot_sha256
				AND a.stepup_id IS NOT NULL),
			k.custodian_ref,k.public_key,k.valid_from,k.valid_until,k.registered_at,k.revoked_at
		FROM refund_external_review_evidence e
		JOIN refund_financial_review_documents d ON d.evidence_id=e.id
		JOIN refund_archive_trusted_keys k ON k.id=$5 AND k.shop_id=e.shop_id AND k.kind=e.kind
		WHERE e.shop_id=$1 AND e.payment_id=$2 AND e.refund_id=$3 AND e.claim_id=$4 AND e.id=$6
		FOR SHARE OF k`,scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID,keyID,evidenceID).Scan(
		&x.manifest.ArchiveRef,&x.manifest.Kind,&x.manifest.ArtifactSHA256,&x.manifest.SnapshotSHA256,&x.collector,&x.collectedAt,
		&x.current,&x.strongIntake,&x.manifest.CustodianRef,&x.publicKey,&x.validFrom,&x.validUntil,&x.registeredAt,&x.revokedAt)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	return &x,nil
}

func (x *archiveVerificationContext) validAt(now time.Time) bool {
	m:=x.manifest
	return !x.revokedAt.Valid && !now.Before(x.validFrom) && now.Before(x.validUntil) &&
		!m.IssuedAt.Before(x.validFrom) && !m.IssuedAt.Before(x.registeredAt.Truncate(time.Second)) &&
		!m.IssuedAt.Before(x.collectedAt.Truncate(time.Second)) && !m.IssuedAt.After(now) &&
		!m.ExpiresAt.After(x.validUntil) && now.Before(m.ExpiresAt)
}

func (x *archiveVerificationContext) receipt(signature []byte,verifiedAt,now time.Time) *entity.RefundArchiveProvenance {
	m:=x.manifest
	valid:=m.Verify(x.publicKey,signature)
	trust:=x.validAt(now)
	// The recorded verification must have been within the intake window.
	historicalTiming:=!verifiedAt.Before(m.IssuedAt) && verifiedAt.Before(m.ExpiresAt) &&
		verifiedAt.Sub(m.IssuedAt)<=10*time.Minute
	return &entity.RefundArchiveProvenance{AttestationID:m.AttestationID,EvidenceID:m.EvidenceID,KeyID:m.KeyID,
		CustodianRef:m.CustodianRef,VerifiedAt:verifiedAt,ExpiresAt:m.ExpiresAt,SignatureValid:valid,
		CurrentSnapshot:x.current,CustodianTrustCurrent:trust,ArchiveProvenanceCurrent:valid && trust && x.current && x.strongIntake && historicalTiming,
		Source:"archive_custodian"}
}

func (r *RefundFinancialReviewPostgres) RecordRefundArchiveProvenance(ctx context.Context,scope entity.RefundFinancialReviewScope,actor entity.RefundFinancialReviewActor,evidenceID uuid.UUID,input entity.RefundArchiveSubmission) (*entity.RefundArchiveProvenance,error) {
	conflict:=repository.ErrRefundFinancialReviewConflict
	if !scope.Valid() || !actor.StepUpValid() || evidenceID==uuid.Nil || !input.Valid() { return nil,conflict }
	// Hash before opening DB locks. No archive bytes in SQL, logs or response.
	digest:=entity.RefundArchiveArtifactDigest(input.Artifact)
	input.Artifact=nil
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var proofID,lockedID uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT authorize_refund_financial_review($1,$2,$3,$4,$5,'reviewer')`,
		scope.ShopID,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&proofID)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	err=tx.QueryRowContext(ctx,`SELECT id FROM payment_refunds WHERE id=$1 AND payment_id=$2 AND shop_id=$3 AND status='requested' FOR UPDATE NOWAIT`,
		scope.RefundID,scope.PaymentID,scope.ShopID).Scan(&lockedID)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	x,err:=loadArchiveVerificationContext(ctx,tx,scope,evidenceID,input.KeyID)
	if err!=nil { return nil,err }
	x.manifest.AttestationID=input.AttestationID
	x.manifest.IssuedAt=input.IssuedAt
	x.manifest.ExpiresAt=input.ExpiresAt
	var now time.Time
	err=tx.QueryRowContext(ctx,`SELECT clock_timestamp()`).Scan(&now)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	if x.collector==actor.UserID || !x.current || !x.strongIntake || digest!=x.manifest.ArtifactSHA256 ||
		input.ExpectedSnapshotSHA256!=x.manifest.SnapshotSHA256 || !x.validAt(now) ||
		now.Sub(input.IssuedAt)>10*time.Minute || !x.manifest.Verify(x.publicKey,input.Signature) { return nil,conflict }
	var recorded time.Time
	err=tx.QueryRowContext(ctx,`INSERT INTO refund_archive_attestations(id,evidence_id,key_id,artifact_sha256,snapshot_sha256,
		issued_at,expires_at,signature,reviewer_id,stepup_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING verified_at`,input.AttestationID,evidenceID,input.KeyID,digest,
		input.ExpectedSnapshotSHA256,input.IssuedAt,input.ExpiresAt,input.Signature,actor.UserID.String(),proofID).Scan(&recorded)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	result:=x.receipt(input.Signature,recorded,recorded)
	if !result.Safe(evidenceID) || !result.ArchiveProvenanceCurrent { return nil,conflict }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return result,nil
}

func (r *RefundFinancialReviewPostgres) LoadRefundArchiveProvenance(ctx context.Context,scope entity.RefundFinancialReviewScope,actor entity.RefundFinancialReviewActor,evidenceID,attestationID uuid.UUID) (*entity.RefundArchiveProvenance,error) {
	if !scope.Valid() || !actor.StepUpValid() || evidenceID==uuid.Nil || attestationID==uuid.Nil { return nil,repository.ErrRefundFinancialReviewForbidden }
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var proofID,keyID uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT authorize_refund_financial_review($1,$2,$3,$4,$5,'read')`,scope.ShopID,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&proofID)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	var issued,expires,verified time.Time
	var signature []byte
	var digest,snapshot string
	err=tx.QueryRowContext(ctx,`SELECT a.key_id,a.issued_at,a.expires_at,a.verified_at,a.signature,a.artifact_sha256,a.snapshot_sha256
		FROM refund_archive_attestations a JOIN refund_external_review_evidence e ON e.id=a.evidence_id
		WHERE a.id=$1 AND e.id=$2 AND e.shop_id=$3 AND e.payment_id=$4 AND e.refund_id=$5 AND e.claim_id=$6`,
		attestationID,evidenceID,scope.ShopID,scope.PaymentID,scope.RefundID,scope.ClaimID).Scan(&keyID,&issued,&expires,&verified,&signature,&digest,&snapshot)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	x,err:=loadArchiveVerificationContext(ctx,tx,scope,evidenceID,keyID)
	if err!=nil { return nil,err }
	if digest!=x.manifest.ArtifactSHA256 || snapshot!=x.manifest.SnapshotSHA256 { return nil,repository.ErrRefundFinancialReviewConflict }
	x.manifest.AttestationID=attestationID
	x.manifest.IssuedAt=issued
	x.manifest.ExpiresAt=expires
	var now time.Time
	err=tx.QueryRowContext(ctx,`SELECT clock_timestamp()`).Scan(&now)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	result:=x.receipt(signature,verified,now)
	if !result.Safe(evidenceID) { return nil,repository.ErrRefundFinancialReviewConflict }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return result,nil
}

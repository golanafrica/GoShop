package integration

import (
	"context"
	"database/sql"
	"Goshop/infrastructure/postgres"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	cryptoinfra "Goshop/infrastructure/crypto"
	paymentpostgres "Goshop/infrastructure/postgres/payment"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

// Isolated identities and sessions, no provider or production money.
func refundFinancialActor(t *testing.T,runtime,operator *sql.DB,shop uuid.UUID,role,capability string) entity.RefundFinancialReviewActor {
	t.Helper()
	a,_:=refundFinancialActorWithSecret(t,runtime,operator,shop,role,capability)
	return a
}

func refundFinancialActorWithSecret(t *testing.T,runtime,operator *sql.DB,shop uuid.UUID,role,capability string) (entity.RefundFinancialReviewActor,string) {
	t.Helper()
	a:=entity.RefundFinancialReviewActor{UserID:uuid.New(),SessionID:uuid.NewString(),TokenDigest:entity.HashToken("synthetic-"+uuid.NewString())}
	_,err:=sharedDB.Exec(`INSERT INTO users(id,email,password,role,is_active,status)
		VALUES($1,$2,'test-fixture',$3,true,'active')`,a.UserID.String(),a.UserID.String()+"@example.test",role)
	require.NoError(t,err)
	_,err=sharedDB.Exec(`INSERT INTO user_sessions(user_id,session_token_hash,session_id,ip_address,expires_at)
		VALUES($1,$2,$3,'127.0.0.1',clock_timestamp()+interval '30 minutes')`,a.UserID.String(),a.TokenDigest,a.SessionID)
	require.NoError(t,err)
	if capability!="" && capability!="grant_manager" {
		_,err=sharedDB.Exec(`INSERT INTO refund_financial_review_grants(shop_id,user_id,capability,enabled)
			VALUES($1,$2,$3,true)`,shop,a.UserID.String(),capability)
		require.NoError(t,err)
	}
	secret,_,err:=entity.GenerateTOTPSecret(a.UserID.String()+"@example.test")
	require.NoError(t,err)
	encrypted,err:=cryptoinfra.Encrypt(secret)
	require.NoError(t,err)
	_,err=sharedDB.Exec(`INSERT INTO user_2fa(user_id,secret_encrypted,is_enabled,enabled_at) VALUES($1,$2,true,clock_timestamp())`,a.UserID.String(),encrypted)
	require.NoError(t,err)
	if capability=="grant_manager" {
		var revision int64
		require.NoError(t,operator.QueryRow("SELECT public.provision_refund_grant_manager($1,$2,true,0)",shop,a.UserID.String()).Scan(&revision))
		require.Equal(t,int64(1),revision)
	}
	a.StepUpDigest=entity.HashToken("unissued")
	if capability!="" && (role=="admin" || role=="super_admin") {
		purpose:="review"
		if capability=="grant_manager" { purpose="manage_grants" }
		uc:=paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(runtime))
		code,err:=totp.GenerateCode(secret,time.Now())
		require.NoError(t,err)
		type result struct { proof *entity.RefundFinancialStepUp; err error }
		results:=make(chan result,2)
		for i:=0;i<2;i++ { go func(actor entity.RefundFinancialReviewActor){ p,e:=uc.IssueStepUp(context.Background(),shop,actor,purpose,code); results<-result{p,e} }(a) }
		successes:=0
		for i:=0;i<2;i++ {
			r:=<-results
			if r.err!=nil { require.ErrorIs(t,r.err,repository.ErrRefundFinancialReviewForbidden); continue }
			require.NotNil(t,r.proof)
			require.Len(t,r.proof.Token,64)
			successes++
			a.StepUpDigest=entity.HashToken(r.proof.Token)
		}
		require.Equal(t,1,successes)
	}
	return a,secret
}

type financialReviewFixture struct {
	runtime *sql.DB
	scope entity.RefundFinancialReviewScope
	reviewer entity.RefundFinancialReviewActor
	evidenceID uuid.UUID
	attestationID uuid.UUID
	digest string
}

// Called after the first correction made all six PR189 unverified artifacts
// historical. Complete documentary review still cannot settle a conflict.
func exerciseRefundFinancialReview(t *testing.T,ctx context.Context,scope entity.RefundFinancialReviewScope) financialReviewFixture {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY","0123456789abcdef0123456789abcdef")
	runtime,_:=newRefundRestrictedDB(t,"goshop_refund_runtime")
	operator,_:=newRefundRestrictedDB(t,"goshop_refund_trust_operator")
	require.NoError(t,postgres.ValidateRefundRuntimePrivileges(ctx,runtime))
	uc:=paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(runtime))
	collector:=refundFinancialActor(t,runtime,operator,scope.ShopID,"admin","collector")
	reviewer1:=refundFinancialActor(t,runtime,operator,scope.ShopID,"admin","reviewer")
	reviewer2:=refundFinancialActor(t,runtime,operator,scope.ShopID,"super_admin","reviewer")
	merchant:=refundFinancialActor(t,runtime,operator,scope.ShopID,"merchant","reviewer")
	ungranted,targetSecret:=refundFinancialActorWithSecret(t,runtime,operator,scope.ShopID,"admin","")
	manager:=refundFinancialActor(t,runtime,operator,scope.ShopID,"super_admin","grant_manager")
	_,err:=uc.Inspect(ctx,scope,ungranted)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	_,err=uc.Inspect(ctx,scope,manager)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	_,err=uc.Grant(ctx,scope.ShopID,ungranted.UserID,collector)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	enable:=true
	rev:=int64(0)
	grant:=entity.RefundFinancialGrantInput{Capability:"reviewer",Enabled:&enable,ExpectedRevision:&rev}
	_,err=uc.ChangeGrant(ctx,scope.ShopID,manager.UserID,manager,grant)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	current,err:=uc.Grant(ctx,scope.ShopID,ungranted.UserID,manager)
	require.NoError(t,err)
	require.Zero(t,current.Revision)
	newRevision,err:=uc.ChangeGrant(ctx,scope.ShopID,ungranted.UserID,manager,grant)
	require.NoError(t,err)
	require.Equal(t,int64(1),newRevision)
	_,err=uc.ChangeGrant(ctx,scope.ShopID,ungranted.UserID,manager,grant)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	code,err:=totp.GenerateCode(targetSecret,time.Now())
	require.NoError(t,err)
	step,err:=uc.IssueStepUp(ctx,scope.ShopID,ungranted,"review",code)
	require.NoError(t,err)
	ungranted.StepUpDigest=entity.HashToken(step.Token)
	_,err=uc.Inspect(ctx,scope,ungranted)
	require.NoError(t,err)
	enable=false
	rev=1
	newRevision,err=uc.ChangeGrant(ctx,scope.ShopID,ungranted.UserID,manager,grant)
	require.NoError(t,err)
	require.Equal(t,int64(2),newRevision)
	_,err=uc.Inspect(ctx,scope,ungranted)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	var auditCount int
	require.NoError(t,sharedDB.QueryRow(`SELECT count(*) FROM refund_financial_grant_history WHERE shop_id=$1 AND target_user_id=$2 AND source='authenticated_manager' AND actor_id=$3 AND stepup_id IS NOT NULL`,scope.ShopID,ungranted.UserID.String(),manager.UserID.String()).Scan(&auditCount))
	require.Equal(t,2,auditCount)
	_,err=uc.ListDocuments(ctx,scope,merchant,50,0)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	bad:=collector
	bad.StepUpDigest=""
	_,err=uc.Inspect(ctx,scope,bad)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	bad=collector
	bad.StepUpDigest=reviewer1.StepUpDigest
	_,err=uc.Inspect(ctx,scope,bad)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	bad=collector
	bad.TokenDigest=entity.HashToken("wrong token")
	_,err=uc.Inspect(ctx,scope,bad)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	bad=collector
	bad.SessionID=reviewer1.SessionID
	_,err=uc.Inspect(ctx,scope,bad)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	foreign:=scope
	foreign.ShopID=uuid.New()
	_,err=uc.ListDocuments(ctx,foreign,collector,50,0)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	conn,err:=runtime.Conn(ctx)
	require.NoError(t,err)
	_,err=conn.ExecContext(ctx,"CREATE TEMP TABLE refund_financial_review_grants(bogus int)")
	require.NoError(t,err)
	var proofID uuid.UUID
	require.NoError(t,conn.QueryRowContext(ctx,"SELECT public.authorize_refund_financial_review($1,$2,$3,$4,$5,'read')",
		scope.ShopID,collector.UserID.String(),collector.SessionID,collector.TokenDigest,collector.StepUpDigest).Scan(&proofID))
	_,err=conn.ExecContext(ctx,"DROP TABLE pg_temp.refund_financial_review_grants")
	require.NoError(t,err)
	require.NoError(t,conn.Close())
	before,err:=uc.Inspect(ctx,scope,collector)
	require.NoError(t,err)
	require.True(t,before.Safe(scope))
	require.Zero(t,before.CurrentRecords)
	require.Equal(t,int64(6),before.HistoricalRecords)
	accept:=entity.RefundFinancialReviewDecision{ExpectedSnapshotSHA256:before.SnapshotSHA256,Action:"document_accepted",ReasonCode:"document_reviewed"}
	kinds:=[]entity.RefundReviewEvidenceKind{entity.RefundReviewMovementStatement,entity.RefundReviewActualFees,
		entity.RefundReviewCustomerCredit,entity.RefundReviewExclusiveLiquidity,entity.RefundReviewFinalityPolicy,entity.RefundReviewSubmissionIdentity}
	var first,archiveAttestation uuid.UUID
	for n,kind:=range kinds {
		input:=entity.RefundFinancialEvidenceInput{Kind:kind,ArchiveRef:uuid.New(),ArtifactSHA256:fmt.Sprintf("%064x",100+n),
			ExpectedSnapshotSHA256:before.SnapshotSHA256,CollectedAt:time.Now().UTC()}
		if n==0 {
			_,err=uc.Collect(ctx,scope,reviewer1,input)
			require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
		}
		if n==0 { input.ArtifactSHA256=entity.RefundArchiveArtifactDigest([]byte("synthetic archived statement")) }
		id,err:=uc.Collect(ctx,scope,collector,input)
		require.NoError(t,err)
		require.NotEqual(t,uuid.Nil,id)
		var role string
		require.NoError(t,sharedDB.QueryRow("SELECT actor_role FROM refund_financial_review_events WHERE evidence_id=$1 AND action='collected'",id).Scan(&role))
		require.Equal(t,"admin",role)
		if n==0 {
			first=id
			archiveAttestation=exerciseArchiveProvenance(t,ctx,operator,uc,scope,collector,reviewer1,id,input)
			_,err=uc.Collect(ctx,scope,collector,input)
			require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
			_,err=uc.Decide(ctx,scope,collector,id,accept)
			require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
		}
		if n==0 {
			// Two simultaneous attempts by the same identity must yield one
			// append only, regardless of session/refund lock acquisition.
			start:=make(chan struct{})
			results:=make(chan error,2)
			for attempt:=0;attempt<2;attempt++ {
				go func(){ <-start; _,e:=uc.Decide(ctx,scope,reviewer1,id,accept); results<-e }()
			}
			close(start)
			successes:=0
			for attempt:=0;attempt<2;attempt++ {
				e:=<-results
				if e==nil { successes++ } else { require.ErrorIs(t,e,repository.ErrRefundFinancialReviewConflict) }
			}
			require.Equal(t,1,successes)
		} else {
			_,err=uc.Decide(ctx,scope,reviewer1,id,accept)
			require.NoError(t,err)
		}
		_,err=uc.Decide(ctx,scope,reviewer1,id,accept)
		require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	}
	half,err:=uc.Inspect(ctx,scope,reviewer1)
	require.NoError(t,err)
	require.Equal(t,int64(6),half.AuthenticatedIntakes)
	require.Zero(t,half.DoubleReviewedRecords)
	require.False(t,half.DocumentaryReviewComplete)
	docs,err:=uc.ListDocuments(ctx,scope,reviewer2,100,0)
	require.NoError(t,err)
	require.Len(t,docs,12)
	// Revoked session prevents any decision; no JWT role-only bypass.
	_,err=sharedDB.Exec("UPDATE user_sessions SET is_active=false,revoked_at=clock_timestamp() WHERE session_id=$1",reviewer2.SessionID)
	require.NoError(t,err)
	_,err=uc.Decide(ctx,scope,reviewer2,first,accept)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	// A different current independent reviewer provides the second opinion.
	reviewer3:=refundFinancialActor(t,runtime,operator,scope.ShopID,"admin","reviewer")
	// An existing reviewer grant cannot make the collector independent.
	_,err=sharedDB.Exec("UPDATE refund_financial_review_grants SET capability='reviewer' WHERE shop_id=$1 AND user_id=$2",scope.ShopID,collector.UserID.String())
	require.NoError(t,err)
	_,err=uc.Decide(ctx,scope,collector,first,accept)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	for _,d:=range docs {
		if !d.CurrentSnapshot {
			require.False(t,d.AuthenticatedIntake)
			_,err=uc.Decide(ctx,scope,reviewer3,d.EvidenceID,accept)
			require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
			continue
		}
		_,err=uc.Decide(ctx,scope,reviewer3,d.EvidenceID,accept)
		require.NoError(t,err)
	}
	full,err:=uc.Inspect(ctx,scope,reviewer3)
	require.NoError(t,err)
	require.True(t,full.Safe(scope))
	require.Equal(t,int64(6),full.DoubleReviewedRecords)
	require.True(t,full.DocumentaryReviewComplete)
	require.False(t,full.EvidenceAuthenticated)
	require.False(t,full.ProviderFinalityVerified)
	require.False(t,full.SettlementAllowed)

	// A new independent rejection blocks completion and cannot be overwritten.
	rejector:=refundFinancialActor(t,runtime,operator,scope.ShopID,"admin","reviewer")
	reject:=accept
	reject.Action="document_rejected"
	reject.ReasonCode="amount_mismatch"
	event,err:=uc.Decide(ctx,scope,rejector,first,reject)
	require.NoError(t,err)
	_,err=uc.Decide(ctx,scope,rejector,first,accept)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	rejected,err:=uc.Inspect(ctx,scope,reviewer3)
	require.NoError(t,err)
	require.Equal(t,int64(1),rejected.RejectedRecords)
	require.Equal(t,int64(5),rejected.DoubleReviewedRecords)
	require.False(t,rejected.DocumentaryReviewComplete)
	for _,q:=range []string{
		"UPDATE refund_financial_review_events SET action='document_accepted' WHERE id=$1",
		"DELETE FROM refund_financial_review_events WHERE id=$1",
	} {
		_,err=sharedDB.Exec(q,event)
		require.ErrorContains(t,err,"immutable")
	}
	_,err=sharedDB.Exec("UPDATE refund_financial_review_status SET settlement_allowed=true WHERE claim_id=$1",scope.ClaimID)
	require.Error(t,err)
	// Missing factor and persistent lockout fail closed.
	lockActor,lockSecret:=refundFinancialActorWithSecret(t,runtime,operator,scope.ShopID,"admin","")
	_,err=sharedDB.Exec("INSERT INTO refund_financial_review_grants(shop_id,user_id,capability,enabled) VALUES($1,$2,'reviewer',true)",scope.ShopID,lockActor.UserID.String())
	require.NoError(t,err)
	_,err=sharedDB.Exec("UPDATE user_2fa SET is_enabled=false WHERE user_id=$1",lockActor.UserID.String())
	require.NoError(t,err)
	valid,err:=totp.GenerateCode(lockSecret,time.Now())
	require.NoError(t,err)
	_,err=uc.IssueStepUp(ctx,scope.ShopID,lockActor,"review",valid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	_,err=sharedDB.Exec("UPDATE user_2fa SET is_enabled=true WHERE user_id=$1",lockActor.UserID.String())
	require.NoError(t,err)
	previous,err:=totp.GenerateCode(lockSecret,time.Now().Add(-30*time.Second))
	require.NoError(t,err)
	next,err:=totp.GenerateCode(lockSecret,time.Now().Add(30*time.Second))
	require.NoError(t,err)
	invalid:="000000"
	for n:=0;invalid==valid || invalid==previous || invalid==next;n++ { invalid=fmt.Sprintf("%06d",n+1) }
	for i:=0;i<5;i++ {
		_,err=uc.IssueStepUp(ctx,scope.ShopID,lockActor,"review",invalid)
		require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	}
	valid,err=totp.GenerateCode(lockSecret,time.Now())
	require.NoError(t,err)
	_,err=uc.IssueStepUp(ctx,scope.ShopID,lockActor,"review",valid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	var attempts int
	require.NoError(t,sharedDB.QueryRow("SELECT failed_attempts FROM refund_financial_totp_state WHERE user_id=$1 AND locked_until>clock_timestamp()",lockActor.UserID.String()).Scan(&attempts))
	require.Equal(t,5,attempts)
	_,err=sharedDB.Exec("SELECT authorize_refund_financial_review($1,$2,$3,$4,'read')",scope.ShopID,reviewer3.UserID.String(),reviewer3.SessionID,reviewer3.TokenDigest)
	require.ErrorContains(t,err,"step-up required")
	return financialReviewFixture{runtime:runtime,scope:scope,reviewer:reviewer3,evidenceID:first,attestationID:archiveAttestation,digest:before.SnapshotSHA256}
}

func assertFinancialReviewInvalidated(t *testing.T,ctx context.Context,f financialReviewFixture) {
	t.Helper()
	uc:=paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(f.runtime))
	x,err:=uc.Inspect(ctx,f.scope,f.reviewer)
	require.NoError(t,err)
	require.True(t,x.Safe(f.scope))
	require.NotEqual(t,f.digest,x.SnapshotSHA256)
	require.Equal(t,int64(12),x.HistoricalRecords)
	require.Zero(t,x.CurrentRecords)
	require.Zero(t,x.DoubleReviewedRecords)
	require.False(t,x.DocumentaryReviewComplete)
	provenance,err:=uc.ArchiveProvenance(ctx,f.scope,f.reviewer,f.evidenceID,f.attestationID)
	require.NoError(t,err)
	require.True(t,provenance.SignatureValid)
	require.False(t,provenance.CurrentSnapshot)
	require.False(t,provenance.ArchiveProvenanceCurrent)
	require.False(t,provenance.SettlementAllowed)
	_,err=uc.Decide(ctx,f.scope,f.reviewer,f.evidenceID,entity.RefundFinancialReviewDecision{
		ExpectedSnapshotSHA256:f.digest,Action:"document_accepted",ReasonCode:"document_reviewed",
	})
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
}

func exerciseArchiveProvenance(t *testing.T,ctx context.Context,operator *sql.DB,uc *paymentusecase.RefundFinancialReviewUsecase,scope entity.RefundFinancialReviewScope,collector,reviewer entity.RefundFinancialReviewActor,evidenceID uuid.UUID,evidence entity.RefundFinancialEvidenceInput) uuid.UUID {
	t.Helper()
	bytes:=[]byte("synthetic archived statement")
	makeProof:=func() entity.RefundArchiveSubmission {
		pub,priv,err:=ed25519.GenerateKey(rand.Reader)
		require.NoError(t,err)
		key,custodian,attestation:=uuid.New(),uuid.New(),uuid.New()
		_,err=operator.Exec(`INSERT INTO refund_archive_trusted_keys(id,shop_id,kind,custodian_ref,public_key,valid_from,valid_until)
			VALUES($1,$2,$3,$4,$5,clock_timestamp()-interval '1 minute',clock_timestamp()+interval '2 hours')`,
			key,scope.ShopID,string(evidence.Kind),custodian,[]byte(pub))
		require.NoError(t,err)
		var now time.Time
		require.NoError(t,sharedDB.QueryRow("SELECT date_trunc('second',clock_timestamp())").Scan(&now))
		m:=entity.RefundArchiveManifest{Scope:scope,EvidenceID:evidenceID,ArchiveRef:evidence.ArchiveRef,AttestationID:attestation,
			KeyID:key,CustodianRef:custodian,Kind:evidence.Kind,ArtifactSHA256:evidence.ArtifactSHA256,SnapshotSHA256:evidence.ExpectedSnapshotSHA256,
			IssuedAt:now,ExpiresAt:now.Add(time.Hour)}
		msg,ok:=m.Canonical()
		require.True(t,ok)
		return entity.RefundArchiveSubmission{AttestationID:attestation,KeyID:key,ExpectedSnapshotSHA256:m.SnapshotSHA256,
			IssuedAt:m.IssuedAt,ExpiresAt:m.ExpiresAt,Signature:ed25519.Sign(priv,msg),Artifact:bytes}
	}
	proof:=makeProof()
	_,err:=uc.VerifyArchive(ctx,scope,collector,evidenceID,proof)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	invalid:=proof
	invalid.Artifact=[]byte("different archive")
	_,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,invalid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	invalid=proof
	invalid.Signature=append([]byte(nil),proof.Signature...)
	invalid.Signature[0]^=1
	_,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,invalid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	invalid=proof
	invalid.KeyID=uuid.New()
	_,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,invalid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	invalid=proof
	invalid.ExpectedSnapshotSHA256=entity.RefundArchiveArtifactDigest([]byte("wrong snapshot"))
	_,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,invalid)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	foreign:=scope
	foreign.ShopID=uuid.New()
	_,err=uc.VerifyArchive(ctx,foreign,reviewer,evidenceID,proof)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	receipt,err:=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,proof)
	require.NoError(t,err)
	require.True(t,receipt.Safe(evidenceID))
	require.True(t,receipt.ArchiveProvenanceCurrent)
	require.False(t,receipt.ProviderEvidenceAuthenticated)
	require.False(t,receipt.SettlementAllowed)
	_,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,proof)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
	_,err=sharedDB.Exec("UPDATE refund_archive_attestations SET signature=decode(repeat('00',64),'hex') WHERE id=$1",proof.AttestationID)
	require.ErrorContains(t,err,"immutable")
	_,err=sharedDB.Exec("UPDATE refund_archive_trusted_keys SET kind='actual_fees' WHERE id=$1",proof.KeyID)
	require.ErrorContains(t,err,"immutable")
	_,err=operator.Exec("UPDATE refund_archive_trusted_keys SET revoked_at=clock_timestamp() WHERE id=$1",proof.KeyID)
	require.NoError(t,err)
	receipt,err=uc.ArchiveProvenance(ctx,scope,collector,evidenceID,proof.AttestationID)
	require.NoError(t,err)
	require.True(t,receipt.SignatureValid)
	require.False(t,receipt.CustodianTrustCurrent)
	require.False(t,receipt.ArchiveProvenanceCurrent)
	_,err=operator.Exec("UPDATE refund_archive_trusted_keys SET revoked_at=NULL WHERE id=$1",proof.KeyID)
	require.ErrorContains(t,err,"immutable")
	// New key can produce a new receipt, without erasing the revoked one.
	second:=makeProof()
	receipt,err=uc.VerifyArchive(ctx,scope,reviewer,evidenceID,second)
	require.NoError(t,err)
	require.True(t,receipt.ArchiveProvenanceCurrent)
	return second.AttestationID
}

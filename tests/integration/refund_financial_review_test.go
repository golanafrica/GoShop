package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	paymentpostgres "Goshop/infrastructure/postgres/payment"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Isolated identities and sessions, no provider or production money.
func refundFinancialActor(t *testing.T,shop uuid.UUID,role,capability string) entity.RefundFinancialReviewActor {
	t.Helper()
	a:=entity.RefundFinancialReviewActor{UserID:uuid.New(),SessionID:uuid.NewString(),TokenDigest:entity.HashToken("synthetic-"+uuid.NewString())}
	_,err:=sharedDB.Exec(`INSERT INTO users(id,email,password,role,is_active,status)
		VALUES($1,$2,'test-fixture',$3,true,'active')`,a.UserID.String(),a.UserID.String()+"@example.test",role)
	require.NoError(t,err)
	_,err=sharedDB.Exec(`INSERT INTO user_sessions(user_id,session_token_hash,session_id,ip_address,expires_at)
		VALUES($1,$2,$3,'127.0.0.1',clock_timestamp()+interval '30 minutes')`,a.UserID.String(),a.TokenDigest,a.SessionID)
	require.NoError(t,err)
	if capability!="" {
		_,err=sharedDB.Exec(`INSERT INTO refund_financial_review_grants(shop_id,user_id,capability,enabled)
			VALUES($1,$2,$3,true)`,shop,a.UserID.String(),capability)
		require.NoError(t,err)
	}
	return a
}

type financialReviewFixture struct {
	scope entity.RefundFinancialReviewScope
	reviewer entity.RefundFinancialReviewActor
	evidenceID uuid.UUID
	digest string
}

// Called after the first correction made all six PR189 unverified artifacts
// historical. Complete documentary review still cannot settle a conflict.
func exerciseRefundFinancialReview(t *testing.T,ctx context.Context,scope entity.RefundFinancialReviewScope) financialReviewFixture {
	t.Helper()
	uc:=paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(sharedDB))
	collector:=refundFinancialActor(t,scope.ShopID,"admin","collector")
	reviewer1:=refundFinancialActor(t,scope.ShopID,"admin","reviewer")
	reviewer2:=refundFinancialActor(t,scope.ShopID,"super_admin","reviewer")
	merchant:=refundFinancialActor(t,scope.ShopID,"merchant","reviewer")
	ungranted:=refundFinancialActor(t,scope.ShopID,"admin","")
	_,err:=uc.Inspect(ctx,scope,ungranted)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	_,err=uc.ListDocuments(ctx,scope,merchant,50,0)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
	bad:=collector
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
	before,err:=uc.Inspect(ctx,scope,collector)
	require.NoError(t,err)
	require.True(t,before.Safe(scope))
	require.Zero(t,before.CurrentRecords)
	require.Equal(t,int64(6),before.HistoricalRecords)
	accept:=entity.RefundFinancialReviewDecision{ExpectedSnapshotSHA256:before.SnapshotSHA256,Action:"document_accepted",ReasonCode:"document_reviewed"}
	kinds:=[]entity.RefundReviewEvidenceKind{entity.RefundReviewMovementStatement,entity.RefundReviewActualFees,
		entity.RefundReviewCustomerCredit,entity.RefundReviewExclusiveLiquidity,entity.RefundReviewFinalityPolicy,entity.RefundReviewSubmissionIdentity}
	var first uuid.UUID
	for n,kind:=range kinds {
		input:=entity.RefundFinancialEvidenceInput{Kind:kind,ArchiveRef:uuid.New(),ArtifactSHA256:fmt.Sprintf("%064x",100+n),
			ExpectedSnapshotSHA256:before.SnapshotSHA256,CollectedAt:time.Now().UTC()}
		if n==0 {
			_,err=uc.Collect(ctx,scope,reviewer1,input)
			require.ErrorIs(t,err,repository.ErrRefundFinancialReviewForbidden)
		}
		id,err:=uc.Collect(ctx,scope,collector,input)
		require.NoError(t,err)
		require.NotEqual(t,uuid.Nil,id)
		var role string
		require.NoError(t,sharedDB.QueryRow("SELECT actor_role FROM refund_financial_review_events WHERE evidence_id=$1 AND action='collected'",id).Scan(&role))
		require.Equal(t,"admin",role)
		if n==0 {
			first=id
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
	reviewer3:=refundFinancialActor(t,scope.ShopID,"admin","reviewer")
	// An existing reviewer grant cannot make the collector independent.
	_,err=sharedDB.Exec("UPDATE refund_financial_review_grants SET capability='reviewer' WHERE shop_id=$1 AND user_id=$2",scope.ShopID,collector.UserID.String())
	require.NoError(t,err)
	_,err=uc.Decide(ctx,scope,collector,first,accept)
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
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
	rejector:=refundFinancialActor(t,scope.ShopID,"admin","reviewer")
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
	return financialReviewFixture{scope:scope,reviewer:reviewer3,evidenceID:first,digest:before.SnapshotSHA256}
}

func assertFinancialReviewInvalidated(t *testing.T,ctx context.Context,f financialReviewFixture) {
	t.Helper()
	uc:=paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(sharedDB))
	x,err:=uc.Inspect(ctx,f.scope,f.reviewer)
	require.NoError(t,err)
	require.True(t,x.Safe(f.scope))
	require.NotEqual(t,f.digest,x.SnapshotSHA256)
	require.Equal(t,int64(12),x.HistoricalRecords)
	require.Zero(t,x.CurrentRecords)
	require.Zero(t,x.DoubleReviewedRecords)
	require.False(t,x.DocumentaryReviewComplete)
	_,err=uc.Decide(ctx,f.scope,f.reviewer,f.evidenceID,entity.RefundFinancialReviewDecision{
		ExpectedSnapshotSHA256:f.digest,Action:"document_accepted",ReasonCode:"document_reviewed",
	})
	require.ErrorIs(t,err,repository.ErrRefundFinancialReviewConflict)
}

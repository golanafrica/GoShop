package entity

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundTreasuryStatementStrictCoverageAndMovements(t *testing.T) {
	now:=time.Now().UTC().Truncate(time.Microsecond)
	started:=now.Add(-time.Second)
	submission:=now.Add(-time.Hour)
	id:=uuid.New()
	x:=RefundSettlementReadiness{
		RefundID:id,PaymentID:uuid.New(),ShopID:uuid.New(),ClaimID:uuid.New(),
		Scope:RefundPayoutScope{Environment:"sandbox",OrganizationID:"org",ProjectID:"project",PaymentMethod:"ORANGE_MONEY"},
		LocalReference:RefundPayoutLocalReference(id),ProviderPayoutID:"YPPO-test",Currency:CurrencyXOF,
		PrincipalCents:50000,GuaranteedFeeCeilingCents:200,SubmissionStartedAt:submission,EvidenceCutoff:now.Add(-10*time.Second),
		OutcomeStatus:RefundPayoutOutcomeConflict,FullRecreditObserved:true,FactCount:3,
		Debit:RefundTreasuryMovement{BatchID:uuid.New(),MovementRef:"debit-1",AmountCents:50100,MovementAt:submission.Add(time.Minute)},
		Recredit:RefundTreasuryMovement{BatchID:uuid.New(),MovementRef:"recredit-1",OriginalMovementRef:"debit-1",AmountCents:50100,MovementAt:submission.Add(2*time.Minute)},
		ShadowBatchCount:2,RehearsalCount:2,MovementIdentityMatches:true,JournalMatches:true,RehearsalMatches:true,
		ConsumptionMatches:true,OutcomeMovementsComplete:true,LocalTreasuryMatches:true,StatementContextReady:true,
		SandboxOnly:true,ManualReviewRequired:true,
	}
	q,ok:=x.StatementQuery()
	require.True(t,ok)
	fresh:=func() *RefundTreasuryStatement {
		return &RefundTreasuryStatement{Scope:q.Scope,ProviderPayoutID:q.ProviderPayoutID,LocalReference:q.LocalReference,
			Currency:q.Currency,StatementRef:"stmt-test",Complete:true,CoverageStart:submission,CoverageEnd:now,ObservedAt:now,
			Entries:[]RefundTreasuryStatementEntry{
				{Kind:RefundShadowDebit,MovementRef:x.Debit.MovementRef,ProviderPayoutID:q.ProviderPayoutID,LocalReference:q.LocalReference,Currency:q.Currency,AmountCents:x.Debit.AmountCents,MovementAt:x.Debit.MovementAt},
				{Kind:RefundShadowRecredit,MovementRef:x.Recredit.MovementRef,OriginalMovementRef:x.Recredit.OriginalMovementRef,ProviderPayoutID:q.ProviderPayoutID,LocalReference:q.LocalReference,Currency:q.Currency,AmountCents:x.Recredit.AmountCents,MovementAt:x.Recredit.MovementAt},
			}}
	}
	r:=x.CompareStatement(fresh(),started,now)
	require.True(t,r.StatementMatches)
	require.False(t,r.ProviderTreasuryVerified)
	require.False(t,r.ProviderFinalityVerified)
	require.False(t,r.SettlementAllowed)
	require.False(t,r.RetryAllowed)
	require.False(t,r.ReleaseAllowed)
	for _,tc:=range []struct{name string; edit func(*RefundTreasuryStatement); status string}{
		{"foreign project",func(p *RefundTreasuryStatement){p.Scope.ProjectID="other"},"statement_scope_mismatch_review_required"},
		{"production",func(p *RefundTreasuryStatement){p.Scope.Environment="production"},"statement_scope_mismatch_review_required"},
		{"missing statement ref",func(p *RefundTreasuryStatement){p.StatementRef=""},"statement_scope_mismatch_review_required"},
		{"incomplete",func(p *RefundTreasuryStatement){p.Complete=false},"statement_incomplete_or_stale_review_required"},
		{"late start",func(p *RefundTreasuryStatement){p.CoverageStart=submission.Add(time.Second)},"statement_incomplete_or_stale_review_required"},
		{"old cutoff",func(p *RefundTreasuryStatement){p.CoverageEnd=x.EvidenceCutoff.Add(-time.Second)},"statement_incomplete_or_stale_review_required"},
		{"stale observation",func(p *RefundTreasuryStatement){p.ObservedAt=started.Add(-10*time.Second)},"statement_incomplete_or_stale_review_required"},
		{"future observation",func(p *RefundTreasuryStatement){p.ObservedAt=now.Add(time.Second)},"statement_incomplete_or_stale_review_required"},
		{"missing recredit",func(p *RefundTreasuryStatement){p.Entries=p.Entries[:1]},"statement_movement_count_review_required"},
		{"extra entry",func(p *RefundTreasuryStatement){p.Entries=append(p.Entries,p.Entries[0])},"statement_movement_count_review_required"},
		{"duplicate debit",func(p *RefundTreasuryStatement){p.Entries[1]=p.Entries[0]},"statement_movement_identity_review_required"},
		{"wrong reversal",func(p *RefundTreasuryStatement){p.Entries[1].OriginalMovementRef="other"},"statement_movement_identity_review_required"},
		{"foreign payout entry",func(p *RefundTreasuryStatement){p.Entries[0].ProviderPayoutID="YPPO-other"},"statement_movement_identity_review_required"},
		{"misdated entry",func(p *RefundTreasuryStatement){p.Entries[0].MovementAt=p.Entries[0].MovementAt.Add(time.Second)},"statement_movement_identity_review_required"},
		{"same net different individual amounts",func(p *RefundTreasuryStatement){p.Entries[0].AmountCents+=100;p.Entries[1].AmountCents+=100},"statement_amount_mismatch_review_required"},
	} {
		t.Run(tc.name,func(t *testing.T){p:=fresh();tc.edit(p);r:=x.CompareStatement(p,started,now);require.Equal(t,tc.status,r.Status);require.False(t,r.StatementMatches);require.False(t,r.SettlementAllowed)})
	}
	x.RecreditAnomaly=true
	_,ok=x.StatementQuery()
	require.False(t,ok)
}

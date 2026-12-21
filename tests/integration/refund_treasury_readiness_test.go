package integration

import (
	"context"
	"testing"
	"time"

	"Goshop/domain/entity"

	"github.com/stretchr/testify/require"
)

type refundTreasuryStatementReaderFunc func(context.Context,entity.RefundTreasuryStatementQuery) (*entity.RefundTreasuryStatement,error)

func (f refundTreasuryStatementReaderFunc) ReadRefundTreasuryStatement(ctx context.Context,q entity.RefundTreasuryStatementQuery) (*entity.RefundTreasuryStatement,error) {
	return f(ctx,q)
}

// Test-only fake independent statement. No provider adapter or real money.
func sandboxStatementFor(x entity.RefundSettlementReadiness,q entity.RefundTreasuryStatementQuery) *entity.RefundTreasuryStatement {
	now:=time.Now().UTC()
	p:=&entity.RefundTreasuryStatement{Scope:q.Scope,ProviderPayoutID:q.ProviderPayoutID,LocalReference:q.LocalReference,
		Currency:q.Currency,StatementRef:"statement-test",Complete:true,CoverageStart:q.SubmissionStartedAt,
		CoverageEnd:now,ObservedAt:now}
	add:=func(kind string,v entity.RefundTreasuryMovement) {
		p.Entries=append(p.Entries,entity.RefundTreasuryStatementEntry{Kind:kind,MovementRef:v.MovementRef,
			OriginalMovementRef:v.OriginalMovementRef,ProviderPayoutID:q.ProviderPayoutID,LocalReference:q.LocalReference,
			Currency:q.Currency,AmountCents:v.AmountCents,MovementAt:v.MovementAt})
	}
	add(entity.RefundShadowDebit,x.Debit)
	if x.ShadowBatchCount==2 { add(entity.RefundShadowRecredit,x.Recredit) }
	return p
}

func assertTreasuryReviewBlocked(t *testing.T,r *entity.RefundTreasuryStatementReview) {
	t.Helper()
	require.NotNil(t,r)
	require.True(t,r.Local.Safe())
	require.False(t,r.ProviderTreasuryVerified)
	require.False(t,r.ProviderFinalityVerified)
	require.False(t,r.SettlementAllowed)
	require.False(t,r.RetryAllowed)
	require.False(t,r.ReleaseAllowed)
	require.Contains(t,r.Local.Blockers(),"provider_treasury_not_verified")
	require.Contains(t,r.Local.Blockers(),"provider_finality_not_verified")
	require.Contains(t,r.Local.Blockers(),"production_disabled")
}

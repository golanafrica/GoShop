package entity

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundFinancialReviewNeverGrantsSettlement(t *testing.T) {
	scope:=RefundFinancialReviewScope{uuid.New(),uuid.New(),uuid.New(),uuid.New()}
	x:=RefundFinancialReviewStatus{
		ShopID:scope.ShopID,PaymentID:scope.PaymentID,RefundID:scope.RefundID,ClaimID:scope.ClaimID,
		SnapshotSHA256:strings.Repeat("a",64),CurrentRecords:6,AuthenticatedIntakes:6,DoubleReviewedRecords:6,
		SandboxOnly:true,ManualReviewRequired:true,DocumentaryReviewComplete:true,
	}
	require.True(t,x.Safe(scope))
	for _,tc:=range []struct{name string; edit func(*RefundFinancialReviewStatus)}{
		{"settle",func(v *RefundFinancialReviewStatus){v.SettlementAllowed=true}},
		{"dispatch",func(v *RefundFinancialReviewStatus){v.DispatchAllowed=true}},
		{"retry",func(v *RefundFinancialReviewStatus){v.RetryAllowed=true}},
		{"release",func(v *RefundFinancialReviewStatus){v.ReleaseAllowed=true}},
		{"commission",func(v *RefundFinancialReviewStatus){v.CommissionCreditAllowed=true}},
		{"finality",func(v *RefundFinancialReviewStatus){v.ProviderFinalityVerified=true}},
		{"liquidity",func(v *RefundFinancialReviewStatus){v.ExclusiveLiquidityVerified=true}},
		{"external evidence",func(v *RefundFinancialReviewStatus){v.EvidenceAuthenticated=true}},
		{"some rejected",func(v *RefundFinancialReviewStatus){v.RejectedRecords=1}},
		{"partial quorum",func(v *RefundFinancialReviewStatus){v.DoubleReviewedRecords=5}},
		{"foreign scope",func(v *RefundFinancialReviewStatus){v.ShopID=uuid.New()}},
	} {
		t.Run(tc.name,func(t *testing.T){y:=x;tc.edit(&y);require.False(t,y.Safe(scope))})
	}
}

func TestRefundFinancialDecisionOnlyDocumentary(t *testing.T) {
	d:=RefundFinancialReviewDecision{ExpectedSnapshotSHA256:strings.Repeat("a",64),Action:"document_accepted",ReasonCode:"document_reviewed"}
	require.True(t,d.Valid())
	d.Action="settlement_approved"
	require.False(t,d.Valid())
	d.Action="document_rejected"
	require.False(t,d.Valid())
	d.ReasonCode="amount_mismatch"
	require.True(t,d.Valid())
	d.ExpectedSnapshotSHA256=""
	require.False(t,d.Valid())
}

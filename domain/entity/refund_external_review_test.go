package entity

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundExternalReviewInventoryNeverAuthorizes(t *testing.T) {
	digest := strings.Repeat("a", 64)
	x := RefundExternalReviewInventory{
		RefundID: uuid.New(), PaymentID: uuid.New(), ShopID: uuid.New(), ClaimID: uuid.New(),
		EvidenceCutoff: time.Now(), SnapshotSHA256: digest, ManualReviewRequired: true, SandboxOnly: true,
	}
	require.True(t, x.Safe())
	require.Len(t, x.MissingKinds(), 6)
	for _, k := range x.MissingKinds() {
		x.CurrentKinds = append(x.CurrentKinds, string(k))
	}
	x.CurrentRecords, x.TotalRecords = 6, 7
	x.HistoricalRecords = 1
	require.True(t, x.Safe())
	require.Empty(t, x.MissingKinds())
	require.False(t, x.EvidenceAuthenticated)
	require.False(t, x.ActualFeesVerified)
	require.False(t, x.CustomerCreditVerified)
	require.False(t, x.ExclusiveLiquidityVerified)
	require.False(t, x.ProviderFinalityVerified)
	require.False(t, x.SettlementAllowed)

	for _, tc := range []struct {
		name string
		edit func(*RefundExternalReviewInventory)
	}{
		{"authenticity", func(i *RefundExternalReviewInventory) { i.EvidenceAuthenticated = true }},
		{"finality", func(i *RefundExternalReviewInventory) { i.ProviderFinalityVerified = true }},
		{"fees", func(i *RefundExternalReviewInventory) { i.ActualFeesVerified = true }},
		{"liquidity", func(i *RefundExternalReviewInventory) { i.ExclusiveLiquidityVerified = true }},
		{"customer credit", func(i *RefundExternalReviewInventory) { i.CustomerCreditVerified = true }},
		{"treasury", func(i *RefundExternalReviewInventory) { i.ProviderTreasuryVerified = true }},
		{"dispatch", func(i *RefundExternalReviewInventory) { i.DispatchAllowed = true }},
		{"settlement", func(i *RefundExternalReviewInventory) { i.SettlementAllowed = true }},
		{"retry", func(i *RefundExternalReviewInventory) { i.RetryAllowed = true }},
		{"release", func(i *RefundExternalReviewInventory) { i.ReleaseAllowed = true }},
		{"commission", func(i *RefundExternalReviewInventory) { i.CommissionCreditAllowed = true }},
		{"production", func(i *RefundExternalReviewInventory) { i.SandboxOnly = false }},
		{"not manual", func(i *RefundExternalReviewInventory) { i.ManualReviewRequired = false }},
		{"invalid counts", func(i *RefundExternalReviewInventory) { i.HistoricalRecords = 0 }},
		{"unknown kind", func(i *RefundExternalReviewInventory) { i.CurrentKinds = []string{"approval"} }},
		{"duplicate kind", func(i *RefundExternalReviewInventory) { i.CurrentKinds = []string{"actual_fees", "actual_fees"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			y := x
			tc.edit(&y)
			require.False(t, y.Safe())
			require.Len(t, y.MissingKinds(), 6)
		})
	}
}

func TestRefundReviewEvidenceSubmissionValidation(t *testing.T) {
	s := RefundReviewEvidenceSubmission{
		Kind: RefundReviewActualFees, ArchiveRef: uuid.New(), DeclaredCollectorID: uuid.New(),
		ArtifactSHA256: strings.Repeat("a", 64), ExpectedSnapshotSHA256: strings.Repeat("b", 64),
		CollectedAt: time.Now(),
	}
	require.True(t, s.Valid())
	for _, tc := range []struct {
		name string
		edit func(*RefundReviewEvidenceSubmission)
	}{
		{"unknown kind", func(v *RefundReviewEvidenceSubmission) { v.Kind = "verified" }},
		{"archive missing", func(v *RefundReviewEvidenceSubmission) { v.ArchiveRef = uuid.Nil }},
		{"collector missing", func(v *RefundReviewEvidenceSubmission) { v.DeclaredCollectorID = uuid.Nil }},
		{"zero digest", func(v *RefundReviewEvidenceSubmission) { v.ArtifactSHA256 = strings.Repeat("0", 64) }},
		{"invalid digest", func(v *RefundReviewEvidenceSubmission) { v.ArtifactSHA256 = strings.Repeat("z", 64) }},
		{"snapshot missing", func(v *RefundReviewEvidenceSubmission) { v.ExpectedSnapshotSHA256 = "" }},
		{"time missing", func(v *RefundReviewEvidenceSubmission) { v.CollectedAt = time.Time{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := s
			tc.edit(&v)
			require.False(t, v.Valid())
		})
	}
}

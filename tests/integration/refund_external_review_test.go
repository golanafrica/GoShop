package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Shared with the full uncertain-claim lifecycle test, including real
// PostgreSQL guards, rollback protection, and late provider correction.
func collectUnverifiedRefundEvidence(t *testing.T, uc *paymentusecase.RefundPaymentUsecase, ctx, foreign context.Context, paymentID, refundID, claimID uuid.UUID) string {
	t.Helper()
	x, err := uc.InspectRefundExternalReview(ctx, paymentID, refundID, claimID)
	require.NoError(t, err)
	require.True(t, x.Safe())
	require.Len(t, x.MissingKinds(), 6)
	require.Zero(t, x.TotalRecords)
	_, err = uc.InspectRefundExternalReview(foreign, paymentID, refundID, claimID)
	require.ErrorIs(t, err, repository.ErrRefundExternalReview)
	_, err = uc.InspectRefundExternalReview(ctx, paymentID, refundID, uuid.New())
	require.ErrorIs(t, err, repository.ErrRefundExternalReview)

	// Different DB session timezone must not alter the snapshot fingerprint.
	tx, err := sharedDB.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec("SET LOCAL TIME ZONE 'Africa/Ouagadougou'")
	require.NoError(t, err)
	_, err = tx.Exec("SET LOCAL TIME ZONE 'America/New_York'")
	require.NoError(t, err)
	var digest string
	require.NoError(t, tx.QueryRow("SELECT snapshot_sha256 FROM refund_external_review_inventory WHERE claim_id=$1", claimID).Scan(&digest))
	require.Equal(t, x.SnapshotSHA256, digest)
	require.NoError(t, tx.Commit())

	var receipt *entity.RefundReviewEvidenceReceipt
	var s entity.RefundReviewEvidenceSubmission
	for n, k := range x.MissingKinds() {
		s = entity.RefundReviewEvidenceSubmission{
			Kind: k, ArchiveRef: uuid.New(), DeclaredCollectorID: uuid.New(),
			ArtifactSHA256: fmt.Sprintf("%064x", n+1), ExpectedSnapshotSHA256: x.SnapshotSHA256,
			CollectedAt: time.Now().UTC(),
		}
		receipt, err = uc.RecordUnverifiedRefundEvidence(ctx, paymentID, refundID, claimID, s)
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, receipt.ID)
		require.False(t, receipt.RecordedAt.IsZero())
	}
	// All categories present still leaves every financial authorization false.
	full, err := uc.InspectRefundExternalReview(ctx, paymentID, refundID, claimID)
	require.NoError(t, err)
	require.True(t, full.Safe())
	require.Empty(t, full.MissingKinds())
	require.Equal(t, int64(6), full.CurrentRecords)
	require.Zero(t, full.HistoricalRecords)
	require.False(t, full.EvidenceAuthenticated)
	require.False(t, full.ActualFeesVerified)
	require.False(t, full.ExclusiveLiquidityVerified)
	require.False(t, full.ProviderFinalityVerified)
	require.False(t, full.CustomerCreditVerified)
	require.False(t, full.ProviderTreasuryVerified)
	require.False(t, full.SettlementAllowed)
	require.False(t, full.DispatchAllowed)
	require.False(t, full.RetryAllowed)
	require.False(t, full.ReleaseAllowed)
	require.False(t, full.CommissionCreditAllowed)

	_, err = uc.RecordUnverifiedRefundEvidence(ctx, paymentID, refundID, claimID, s)
	require.Error(t, err) // duplicate is never accepted as proof
	s.ArchiveRef = uuid.New()
	s.ArtifactSHA256 = fmt.Sprintf("%064x", 99)
	_, err = uc.RecordUnverifiedRefundEvidence(foreign, paymentID, refundID, claimID, s)
	require.ErrorIs(t, err, repository.ErrRefundExternalReview)
	s.CollectedAt = x.EvidenceCutoff.Add(-time.Second)
	_, err = uc.RecordUnverifiedRefundEvidence(ctx, paymentID, refundID, claimID, s)
	require.ErrorIs(t, err, repository.ErrRefundExternalReview)
	s.CollectedAt = time.Now().UTC().Add(time.Hour)
	_, err = uc.RecordUnverifiedRefundEvidence(ctx, paymentID, refundID, claimID, s)
	require.Error(t, err)

	for _, q := range []string{
		"UPDATE refund_external_review_evidence SET kind='actual_fees' WHERE id=$1",
		"DELETE FROM refund_external_review_evidence WHERE id=$1",
	} {
		_, err = sharedDB.Exec(q, receipt.ID)
		require.ErrorContains(t, err, "immutable")
	}
	_, err = sharedDB.Exec("UPDATE refund_external_review_inventory SET settlement_allowed=TRUE WHERE claim_id=$1", claimID)
	require.Error(t, err)
	var snapshotMatched bool
	require.NoError(t, sharedDB.QueryRow(`
		SELECT local_snapshot_sha256=refund_external_review_snapshot_hash(local_snapshot)
		  FROM refund_external_review_evidence WHERE id=$1`, receipt.ID).Scan(&snapshotMatched))
	require.True(t, snapshotMatched)
	return x.SnapshotSHA256
}

func assertExternalEvidenceStaleAfterCorrection(t *testing.T, uc *paymentusecase.RefundPaymentUsecase, ctx context.Context, paymentID, refundID, claimID uuid.UUID, oldDigest string) {
	t.Helper()
	x, err := uc.InspectRefundExternalReview(ctx, paymentID, refundID, claimID)
	require.NoError(t, err)
	require.True(t, x.Safe())
	require.NotEqual(t, oldDigest, x.SnapshotSHA256)
	require.Equal(t, int64(6), x.TotalRecords)
	require.Equal(t, int64(6), x.HistoricalRecords)
	require.Zero(t, x.CurrentRecords)
	require.Len(t, x.MissingKinds(), 6)
	s := entity.RefundReviewEvidenceSubmission{
		Kind: entity.RefundReviewActualFees, ArchiveRef: uuid.New(), DeclaredCollectorID: uuid.New(),
		ArtifactSHA256: fmt.Sprintf("%064x", 999), ExpectedSnapshotSHA256: oldDigest,
		CollectedAt: time.Now().UTC(),
	}
	_, err = uc.RecordUnverifiedRefundEvidence(ctx, paymentID, refundID, claimID, s)
	require.ErrorIs(t, err, repository.ErrRefundExternalReview)
	// Direct repository bypass must fail too, including a race after the
	// usecase's read: the SQL trigger compares the current snapshot.
	_, err = sharedDB.Exec(`
		INSERT INTO refund_external_review_evidence
		(id,refund_id,payment_id,shop_id,claim_id,kind,archive_ref,declared_collector_id,artifact_sha256,local_snapshot_sha256,collected_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	`, uuid.New(), refundID, paymentID, x.ShopID, claimID, string(s.Kind), s.ArchiveRef,
		s.DeclaredCollectorID, s.ArtifactSHA256, s.ExpectedSnapshotSHA256, s.CollectedAt)
	require.ErrorContains(t, err, "snapshot unavailable or changed")
}

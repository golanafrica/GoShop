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

var _ repository.RefundExternalReviewRepository = (*PaymentRepositoryPostgres)(nil)

func (r *PaymentRepositoryPostgres) LoadRefundExternalReviewInventory(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundExternalReviewInventory, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil {
		return nil, repository.ErrRefundExternalReview
	}
	var x entity.RefundExternalReviewInventory
	err = r.queryRowContext(ctx, `
		SELECT refund_id,payment_id,shop_id,claim_id,evidence_cutoff,snapshot_sha256,
		       current_kinds,total_records,current_records,historical_records,outcome_status,
		       manual_review_required,sandbox_only,evidence_authenticated,provider_treasury_verified,
		       provider_finality_verified,actual_fees_verified,customer_credit_verified,exclusive_liquidity_verified,
		       dispatch_allowed,settlement_allowed,retry_allowed,release_allowed,commission_credit_allowed
		FROM refund_external_review_inventory
		WHERE refund_id=$1 AND payment_id=$2 AND shop_id=$3 AND claim_id=$4
	`, refundID, paymentID, shopID, claimID).Scan(
		&x.RefundID, &x.PaymentID, &x.ShopID, &x.ClaimID, &x.EvidenceCutoff, &x.SnapshotSHA256,
		pq.Array(&x.CurrentKinds), &x.TotalRecords, &x.CurrentRecords, &x.HistoricalRecords, &x.OutcomeStatus,
		&x.ManualReviewRequired, &x.SandboxOnly, &x.EvidenceAuthenticated, &x.ProviderTreasuryVerified,
		&x.ProviderFinalityVerified, &x.ActualFeesVerified, &x.CustomerCreditVerified, &x.ExclusiveLiquidityVerified,
		&x.DispatchAllowed, &x.SettlementAllowed, &x.RetryAllowed, &x.ReleaseAllowed, &x.CommissionCreditAllowed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundExternalReview
	}
	if err != nil {
		return nil, fmt.Errorf("load refund evidence inventory: %w", err)
	}
	if !x.Safe() || x.ShopID.String() != shopID || x.PaymentID != paymentID || x.RefundID != refundID || x.ClaimID != claimID {
		return nil, repository.ErrRefundExternalReview
	}
	return &x, nil
}

func (r *PaymentRepositoryPostgres) RecordRefundReviewEvidence(ctx context.Context, paymentID, refundID, claimID uuid.UUID, s entity.RefundReviewEvidenceSubmission) (*entity.RefundReviewEvidenceReceipt, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil || !s.Valid() {
		return nil, repository.ErrRefundExternalReview
	}
	var receipt entity.RefundReviewEvidenceReceipt
	// The database locks and rechecks the exact current snapshot before it
	// stamps the immutable record. Duplicate/different snapshot is an error,
	// never silently treated as successful or resumed financial processing.
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_external_review_evidence
		    (id,refund_id,payment_id,shop_id,claim_id,kind,archive_ref,declared_collector_id,
		     artifact_sha256,local_snapshot_sha256,collected_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING id,recorded_at
	`, uuid.New(), refundID, paymentID, shopID, claimID, string(s.Kind), s.ArchiveRef,
		s.DeclaredCollectorID, s.ArtifactSHA256, s.ExpectedSnapshotSHA256, s.CollectedAt).Scan(&receipt.ID, &receipt.RecordedAt)
	if err != nil {
		return nil, fmt.Errorf("record unverified refund evidence: %w", err)
	}
	return &receipt, nil
}

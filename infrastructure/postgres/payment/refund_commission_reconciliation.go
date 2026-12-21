package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
)

var _ repository.RefundCommissionReconciliationReader = (*PaymentRepositoryPostgres)(nil)

func (r *PaymentRepositoryPostgres) LoadRefundCommissionReconciliation(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundCommissionReconciliation, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var out entity.RefundCommissionReconciliation
	err = r.queryRowContext(ctx, `
		SELECT batch_id,refund_id,payment_id,shop_id,escrow_id,kind,reverses_batch_id,
		       original_escrow_status,recorded_at,original_debit_recorded_at,reviewed_at,
		       retained_commission_cents,commission_delta_cents,payment_commission_status,payment_claims_collected,
		       proof_count,revenue_count,exact_revenue_count,wallet_marker_count,exact_wallet_marker_count,
		       source_identity_matches,wallet_ledger_matches,wallet_reserve_matches,platform_ledger_matches,
		       recognition_status,matched_local_commission_cents,
		       sandbox_only,manual_review_required,treasury_verified,commission_credit_allowed,settlement_allowed,
		       retry_allowed,release_allowed
		FROM refund_commission_reconciliation
		WHERE batch_id=$1 AND refund_id=$2 AND payment_id=$3 AND shop_id=$4
	`, batchID, refundID, paymentID, shopID).Scan(
		&out.BatchID, &out.RefundID, &out.PaymentID, &out.ShopID, &out.EscrowID, &out.Kind, &out.ReversesBatchID,
		&out.OriginalEscrowStatus, &out.RecordedAt, &out.OriginalDebitRecordedAt, &out.ReviewedAt,
		&out.RetainedCommissionCents, &out.CommissionDeltaCents, &out.PaymentCommissionStatus, &out.PaymentClaimsCollected,
		&out.ProofCount, &out.RevenueCount, &out.ExactRevenueCount, &out.WalletMarkerCount, &out.ExactWalletMarkerCount,
		&out.SourceIdentityMatches, &out.WalletLedgerMatches, &out.WalletReserveMatches, &out.PlatformLedgerMatches,
		&out.RecognitionStatus, &out.MatchedLocalCommissionCents,
		&out.SandboxOnly, &out.ManualReviewRequired, &out.TreasuryVerified, &out.CommissionCreditAllowed, &out.SettlementAllowed,
		&out.RetryAllowed, &out.ReleaseAllowed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	if err != nil {
		return nil, fmt.Errorf("load refund commission reconciliation: %w", err)
	}
	if !out.SandboxOnly || !out.ManualReviewRequired || out.TreasuryVerified || out.CommissionCreditAllowed ||
		out.SettlementAllowed || out.RetryAllowed || out.ReleaseAllowed || out.CommissionDeltaCents != 0 {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	return &out, nil
}

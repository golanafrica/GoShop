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

var _ repository.RefundEscrowConsumptionRehearsalReader = (*PaymentRepositoryPostgres)(nil)

// LoadRefundEscrowConsumptionRehearsal is tenant-scoped and read-only. It does
// not read provider state, change the escrow, or re-evaluate payout eligibility.
func (r *PaymentRepositoryPostgres) LoadRefundEscrowConsumptionRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundEscrowConsumptionRehearsal, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var out entity.RefundEscrowConsumptionRehearsal
	err = r.queryRowContext(ctx, `
		SELECT batch_id,refund_id,payment_id,shop_id,escrow_id,reverses_batch_id,kind,currency,
		       original_escrow_status,observed_escrow_status,
		       principal_cents,original_fees_cents,original_escrow_total_cents,original_merchant_entitlement_cents,
		       released_principal_before_cents,released_principal_after_cents,
		       refund_consumed_before_cents,refund_consumed_after_cents,refund_consumed_delta_cents,
		       merchant_principal_remaining_before_cents,merchant_principal_remaining_after_cents,
		       escrow_liability_delta_cents,wallet_principal_delta_cents,wallet_outgoing_fee_delta_cents,
		       wallet_balance_delta_cents,wallet_reserved_delta_cents,customer_refunded_principal_delta_cents,provider_cash_delta_cents,
		       retained_commission_cents,commission_delta_cents,commission_review,projected_escrow_state,
		       sandbox_only,settlement_allowed,retry_allowed,release_allowed,recorded_at
		FROM refund_escrow_consumption_rehearsal
		WHERE batch_id=$1 AND refund_id=$2 AND payment_id=$3 AND shop_id=$4
	`, batchID, refundID, paymentID, shopID).Scan(
		&out.BatchID, &out.RefundID, &out.PaymentID, &out.ShopID, &out.EscrowID, &out.ReversesBatchID, &out.Kind, &out.Currency,
		&out.OriginalEscrowStatus, &out.ObservedEscrowStatus,
		&out.PrincipalCents, &out.OriginalFeesCents, &out.OriginalEscrowTotalCents, &out.OriginalMerchantEntitlementCents,
		&out.ReleasedPrincipalBeforeCents, &out.ReleasedPrincipalAfterCents,
		&out.RefundConsumedBeforeCents, &out.RefundConsumedAfterCents, &out.RefundConsumedDeltaCents,
		&out.MerchantPrincipalRemainingBeforeCents, &out.MerchantPrincipalRemainingAfterCents,
		&out.EscrowLiabilityDeltaCents, &out.WalletPrincipalDeltaCents, &out.WalletOutgoingFeeDeltaCents,
		&out.WalletBalanceDeltaCents, &out.WalletReservedDeltaCents, &out.CustomerRefundedPrincipalDeltaCents, &out.ProviderCashDeltaCents,
		&out.RetainedCommissionCents, &out.CommissionDeltaCents, &out.CommissionReview, &out.ProjectedEscrowState,
		&out.SandboxOnly, &out.SettlementAllowed, &out.RetryAllowed, &out.ReleaseAllowed, &out.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	if err != nil {
		return nil, fmt.Errorf("load refund escrow consumption rehearsal: %w", err)
	}
	if !out.SandboxOnly || out.SettlementAllowed || out.RetryAllowed || out.ReleaseAllowed {
		return nil, repository.ErrRefundSettlementRehearsalReview
	}
	return &out, nil
}

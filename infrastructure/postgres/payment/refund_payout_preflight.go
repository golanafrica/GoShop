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

// A single read snapshot, only for the current active owner. The view
// includes the real local funding checks and latest durable pay-in evidence;
// it is not a lock or dispatch claim, and never writes or sends money.
func (r *PaymentRepositoryPostgres) LoadRefundPayoutPreflightSnapshot(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPayoutPreflightSnapshot, error) {
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var out entity.RefundPayoutPreflightSnapshot
	i := &out.Identity
	err = r.queryRowContext(ctx, `
		SELECT refund_id, payment_id, shop_id, local_reference, environment, organization_id,
		       project_id, payment_method, amount_cents, currency, original_payin_ref, payin_source,
		       dest_number, prepared_by, prepared_at, reserved_at, fee_cap_cents, max_debit_cents,
		       transaction_id, payment_intent_id, payin_project_id, observed_at, recorded_at
		FROM refund_payout_preflight_context
		WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND current_owner = $4
		  AND payin_status = 'fresh'
		  AND NOT EXISTS (SELECT 1 FROM refund_payout_dispatch_claims c WHERE c.refund_id = refund_payout_preflight_context.refund_id)
	`, refundID, paymentID, shopID, ownerID).Scan(
		&i.RefundID, &i.PaymentID, &i.ShopID, &i.LocalReference, &i.Scope.Environment, &i.Scope.OrganizationID,
		&i.Scope.ProjectID, &i.Scope.PaymentMethod, &i.AmountCents, &i.Currency, &i.OriginalPayinRef, &i.PayinSource,
		&i.DestNumber, &i.PreparedBy, &i.PreparedAt, &out.ReservedAt, &out.FeeCapCents, &out.MaxDebitCents,
		&out.PayinTransactionID, &out.PayinPaymentIntentID, &out.PayinProjectID, &out.PayinObservedAt, &out.PayinRecordedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	if err != nil {
		return nil, fmt.Errorf("read refund payout preflight: %w", err)
	}
	return &out, nil
}

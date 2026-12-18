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

// LoadRefundPayinExpectation is read-only. It never reserves money or creates
// a payout identity as a side effect of verification. The original pay-in
// and proposed recipient are tied to the current tenant and active owner.
func (r *PaymentRepositoryPostgres) LoadRefundPayinExpectation(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPayinExpectation, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	var out entity.RefundPayinExpectation
	i := &out.Identity
	err = r.queryRowContext(ctx, `
		SELECT refund_id, payment_id, shop_id, local_reference,
		       environment, organization_id, project_id, payment_method, amount_cents,
		       currency, original_payin_ref, payin_source, dest_number,
		       prepared_by, prepared_at, gross_cents, original_fees_cents
		FROM refund_payin_eligible_context
		WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND current_owner = $4
	`, refundID, paymentID, shopID, ownerID).Scan(
		&i.RefundID, &i.PaymentID, &i.ShopID, &i.LocalReference,
		&i.Scope.Environment, &i.Scope.OrganizationID, &i.Scope.ProjectID, &i.Scope.PaymentMethod,
		&i.AmountCents, &i.Currency, &i.OriginalPayinRef, &i.PayinSource, &i.DestNumber,
		&i.PreparedBy, &i.PreparedAt, &out.GrossCents, &out.OriginalFeesCents,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	if err != nil {
		return nil, fmt.Errorf("read refund pay-in expectation: %w", err)
	}
	if err := out.Validate(); err != nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	return &out, nil
}

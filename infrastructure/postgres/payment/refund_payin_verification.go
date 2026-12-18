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
		SELECT pi.refund_id, pi.payment_id, pi.shop_id, pi.local_reference,
		       pi.environment, pi.organization_id, pi.project_id, pi.payment_method, pi.amount_cents,
		       pi.currency, pi.original_payin_ref, pi.payin_source, pi.dest_number,
		       pi.prepared_by, pi.prepared_at, rsv.gross_cents, rsv.original_fees_cents
		FROM refund_payout_identities pi
		JOIN refund_principal_reservations rsv ON rsv.refund_id = pi.refund_id AND rsv.payment_id = pi.payment_id AND rsv.shop_id = pi.shop_id
		JOIN payment_refunds rf ON rf.id = pi.refund_id AND rf.payment_id = pi.payment_id AND rf.shop_id = pi.shop_id
		JOIN payments p ON p.id = rf.payment_id AND p.shop_id = rf.shop_id
		JOIN shops sh ON sh.id = p.shop_id AND sh.is_active AND sh.owner_id = $4
		JOIN orders o ON o.id = p.order_id AND o.id = rsv.order_id AND o.shop_id = p.shop_id AND o.refund_hold_id = rf.id
		JOIN escrow_accounts esc ON esc.id = rsv.escrow_id AND esc.order_id = o.id AND esc.source_type = 'order'
		JOIN refund_merchant_fault_decisions fd ON fd.refund_id = rsv.fault_decision_id AND fd.refund_id = rf.id
		  AND fd.payment_id = p.id AND fd.shop_id = p.shop_id
		JOIN disputes d ON d.id = fd.dispute_id AND d.payment_id = p.id AND d.shop_id = p.shop_id AND d.order_id = o.id
		WHERE pi.refund_id = $1 AND pi.payment_id = $2 AND pi.shop_id = $3
		  AND pi.provider_payout_id IS NULL AND rsv.status = 'reserved' AND rf.status = 'requested'
		  AND p.status = 'success' AND p.refunded_amount_cents = 0 AND p.provider = 'yenga_pay' AND p.currency = 'XOF'
		  AND p.currency = pi.currency AND p.provider_ref = pi.original_payin_ref
		  AND (rf.provider_ref IS NULL OR rf.provider_ref = '' OR rf.provider_ref = p.provider_ref)
		  AND (p.reference_type IS NULL OR p.reference_type = 'order')
		  AND (p.reference_id IS NULL OR p.reference_id = o.id)
		  AND rf.amount_cents = rsv.principal_cents AND pi.amount_cents = rf.amount_cents
		  AND p.amount_cents = rsv.gross_cents AND p.provider_fees_cents = rsv.original_fees_cents
		  AND p.commission_cents = rsv.original_commission_cents AND rsv.commission_reversal_cents = 0
		  AND fd.amount_cents = rf.amount_cents AND fd.outgoing_fee_cap_cents = rsv.merchant_fee_hold_cents
		  AND d.status IN ('pending','under_review')
		  AND esc.total_amount_cents = rsv.gross_cents - rsv.original_fees_cents
		  AND esc.commission_cents = rsv.original_commission_cents
		  AND (
		    (rsv.escrow_already_released AND esc.status = 'released'
		     AND esc.released_amount_cents = esc.total_amount_cents - esc.commission_cents
		     AND rsv.escrow_contribution_cents = 0 AND rsv.merchant_hold_cents = rsv.principal_cents
		     AND rf.funding_status = 'review_required' AND rf.protected_escrow_cents = 0)
		    OR
		    (NOT rsv.escrow_already_released AND esc.status IN ('funds_held','disputed')
		     AND esc.released_amount_cents = 0 AND rf.funding_status = 'escrow_protected'
		     AND rf.protected_escrow_cents = esc.total_amount_cents
		     AND rsv.escrow_contribution_cents = LEAST(rsv.principal_cents, rsv.gross_cents - rsv.original_fees_cents - rsv.original_commission_cents))
		  )
		  AND NOT EXISTS (SELECT 1 FROM payments pp WHERE pp.order_id = o.id AND pp.shop_id = p.shop_id AND pp.id <> p.id
		    AND (pp.reference_type IS NULL OR pp.reference_type = 'order') AND pp.status IN ('success','partially_refunded','refunded'))
		  AND NOT EXISTS (SELECT 1 FROM escrow_accounts ee WHERE ee.order_id = o.id AND ee.source_type = 'order' AND ee.id <> esc.id)
		  AND COALESCE(p.metadata->>'seed_fallback', 'false') = 'false'
		  AND p.metadata->>'payment_source' = pi.payin_source AND p.customer_phone = pi.dest_number
		  AND CASE
		    WHEN p.metadata->>'customer_number' ~ '^[0-9]{8}$' THEN '+226' || (p.metadata->>'customer_number')
		    WHEN p.metadata->>'customer_number' ~ '^226[0-9]{8}$' THEN '+' || (p.metadata->>'customer_number')
		    WHEN p.metadata->>'customer_number' ~ '^00226[0-9]{8}$' THEN '+' || substring(p.metadata->>'customer_number' FROM 3)
		    ELSE p.metadata->>'customer_number'
		  END = pi.dest_number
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

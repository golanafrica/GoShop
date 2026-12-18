package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/repository"

	"github.com/google/uuid"
)

// FindRefundRequestSnapshot reads only an active owner's matching payment and
// refund. It joins the real order, aggregates duplicate/ambiguous evidence,
// and exposes no provider credentials, raw PSP errors, or phone numbers.
func (r *PaymentRepositoryPostgres) FindRefundRequestSnapshot(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*repository.RefundRequestSnapshot, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	var s repository.RefundRequestSnapshot
	var cancelledAt sql.NullTime
	var cancelledBy uuid.NullUUID
	err = r.queryRowContext(ctx, `
		SELECT rf.id, rf.payment_id, rf.shop_id, rf.amount_cents, rf.status,
		       rf.funding_status, rf.protected_escrow_cents, rf.created_at, rf.updated_at,
		       rf.cancelled_at, rf.cancelled_by,
		       p.status, p.amount_cents, p.refunded_amount_cents, COALESCE(p.provider_fees_cents, 0),
		       COALESCE(p.commission_cents, 0),
		       (p.provider_fees_cents IS NOT NULL AND p.commission_cents IS NOT NULL),
		       (o.id IS NOT NULL), COALESCE(o.refund_hold_id = rf.id, FALSE),
		       COALESCE(pc.n, 0), COALESCE(es.n, 0), COALESCE(es.status, ''),
		       COALESCE(es.total, 0), COALESCE(es.released, 0), COALESCE(es.commission, 0),
		       COALESCE(w.balance_cents, 0), COALESCE(w.held_cents, 0) + COALESCE(w.refund_reserved_cents, 0),
		       COALESCE(w.debt_cents, 0), COALESCE(w.is_frozen, TRUE),
		       COALESCE(rsv.principal_cents, 0), COALESCE(rsv.escrow_contribution_cents, 0),
		       COALESCE(rsv.merchant_hold_cents, 0), COALESCE(pi.local_reference, ''),
		       (fd.refund_id IS NOT NULL AND d.id IS NOT NULL), COALESCE(fd.outgoing_fee_cap_cents, 0),
		       COALESCE(rsv.merchant_fee_hold_cents, 0), COALESCE(rsv.fault_decision_id = rf.id, FALSE),
		       COALESCE(rsv.escrow_already_released, FALSE),
		       (pf.refund_id IS NOT NULL), COALESCE(pf.payin_status, 'local_review_required'), COALESCE(dc.status, ''),
		       COALESCE(ov.outcome_status, ''), COALESCE(ov.fee_anomaly,FALSE), COALESCE(ov.recredit_anomaly,FALSE),
		       COALESCE(ov.full_recredit_observed,FALSE), COALESCE(ov.fact_count,0)
		FROM payment_refunds rf
		JOIN payments p ON p.id = rf.payment_id AND p.shop_id = rf.shop_id
		JOIN shops sh ON sh.id = p.shop_id AND sh.owner_id = $4 AND sh.is_active = TRUE
		LEFT JOIN orders o ON o.id = p.order_id AND o.shop_id = p.shop_id
		  AND (p.reference_type IS NULL OR p.reference_type = 'order')
		  AND (p.reference_id IS NULL OR p.reference_id = o.id)
		LEFT JOIN LATERAL (
		  SELECT COUNT(*) AS n FROM payments pp
		  WHERE pp.order_id = o.id AND pp.shop_id = o.shop_id
		    AND (pp.reference_type IS NULL OR pp.reference_type = 'order')
		    AND pp.status IN ('success', 'partially_refunded', 'refunded')
		) pc ON TRUE
		LEFT JOIN LATERAL (
		  SELECT COUNT(*) AS n, MAX(e.status) AS status, MAX(e.total_amount_cents) AS total,
		         MAX(e.released_amount_cents) AS released, MAX(e.commission_cents) AS commission
		  FROM escrow_accounts e WHERE e.source_type = 'order' AND e.order_id = o.id
		) es ON TRUE
		LEFT JOIN merchant_wallets w ON w.shop_id = p.shop_id
		LEFT JOIN refund_principal_reservations rsv ON rsv.refund_id = rf.id AND rsv.payment_id = rf.payment_id
		  AND rsv.shop_id = rf.shop_id AND rsv.status = 'reserved'
		LEFT JOIN refund_merchant_fault_decisions fd ON fd.refund_id = rf.id AND fd.payment_id = p.id AND fd.shop_id = p.shop_id AND fd.amount_cents = rf.amount_cents
		LEFT JOIN disputes d ON d.id = fd.dispute_id AND d.order_id = o.id AND d.payment_id = p.id AND d.shop_id = p.shop_id
		  AND d.status IN ('pending','under_review')
		LEFT JOIN refund_payout_identities pi ON pi.refund_id = rf.id AND pi.payment_id = rf.payment_id AND pi.shop_id = rf.shop_id
		LEFT JOIN refund_payout_preflight_context pf ON pf.refund_id = rf.id AND pf.payment_id = p.id
		  AND pf.shop_id = rf.shop_id AND pf.current_owner = sh.owner_id
		LEFT JOIN refund_payout_dispatch_claims dc ON dc.refund_id = rf.id AND dc.payment_id = p.id AND dc.shop_id = rf.shop_id
		LEFT JOIN refund_payout_outcome_review ov ON ov.refund_id = rf.id AND ov.payment_id = p.id AND ov.shop_id = rf.shop_id
		WHERE rf.id = $1 AND rf.payment_id = $2 AND rf.shop_id = $3
	`, refundID, paymentID, shopID, ownerID).Scan(
		&s.Refund.ID, &s.Refund.PaymentID, &s.Refund.ShopID, &s.Refund.AmountCents,
		&s.Refund.Status, &s.Refund.FundingStatus, &s.Refund.ProtectedEscrowCents,
		&s.Refund.CreatedAt, &s.Refund.UpdatedAt, &cancelledAt, &cancelledBy,
		&s.PaymentStatus, &s.Gross, &s.PreviouslyRefunded, &s.ProviderFees, &s.PaymentCommission,
		&s.StoredFeeAndCommission, &s.MatchedOrder, &s.OwnHold,
		&s.PaidPaymentCount, &s.EscrowCount, &s.EscrowStatus, &s.EscrowTotal, &s.EscrowReleased,
		&s.EscrowCommission, &s.MerchantBalance, &s.MerchantHeld, &s.MerchantDebt, &s.MerchantFrozen,
		&s.PrincipalReserved, &s.PrincipalEscrowReserved, &s.PrincipalMerchantReserved, &s.PayoutLocalReference,
		&s.FaultApproved, &s.FaultOutgoingFeeCap, &s.PrincipalFeeReserved, &s.PrincipalFaultApproved, &s.PrincipalEscrowAlreadyReleased,
		&s.PayoutLocalFundingCovered, &s.PayoutPayinEvidenceStatus, &s.PayoutDispatchClaimStatus,
		&s.PayoutOutcomeReview.Status, &s.PayoutOutcomeReview.FeeAnomaly, &s.PayoutOutcomeReview.RecreditAnomaly,
		&s.PayoutOutcomeReview.FullRecreditObserved, &s.PayoutOutcomeReview.FactCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundRequestNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get refund request snapshot: %w", err)
	}
	if cancelledAt.Valid {
		s.Refund.CancelledAt = &cancelledAt.Time
	}
	if cancelledBy.Valid {
		s.Refund.CancelledBy = &cancelledBy.UUID
	}
	return &s, nil
}

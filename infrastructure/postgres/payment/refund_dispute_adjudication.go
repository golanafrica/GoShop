package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (r *PaymentRepositoryPostgres) AdjudicateRefundDispute(ctx context.Context, in repository.RefundDisputeAdjudicationInput) (*repository.RefundDisputeAdjudication, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund adjudication requires transaction")
	}
	var actor string
	err := r.queryRowContext(ctx, `
		SELECT id FROM users WHERE id = $1 AND role IN ('admin','super_admin')
		  AND is_active AND status = 'active' FOR SHARE
	`, in.ActorID.String()).Scan(&actor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundAdminRequired
	}
	if err != nil {
		return nil, fmt.Errorf("lock adjudicating admin: %w", err)
	}

	// Discover the linkage, then revalidate it under the canonical locks.
	var shopID, orderID uuid.UUID
	var paymentID uuid.NullUUID
	err = r.queryRowContext(ctx, "SELECT shop_id, order_id, payment_id FROM disputes WHERE id = $1", in.DisputeID).
		Scan(&shopID, &orderID, &paymentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundAdjudicationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read dispute linkage: %w", err)
	}
	var owner string
	err = r.queryRowContext(ctx, "SELECT owner_id FROM shops WHERE id = $1 AND is_active FOR SHARE", shopID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock adjudicated shop: %w", err)
	}
	if owner == actor {
		return nil, repository.ErrRefundAdminRequired
	}
	if !paymentID.Valid {
		return nil, repository.ErrRefundResponsibilityReview
	}

	var gross, fees, commission int64
	var payinRef string
	err = r.queryRowContext(ctx, `
		SELECT amount_cents, provider_fees_cents, commission_cents, provider_ref
		FROM payments WHERE id = $1 AND shop_id = $2 AND order_id = $3
		  AND status = 'success' AND refunded_amount_cents = 0
		  AND provider = 'yenga_pay' AND currency = 'XOF'
		  AND provider_ref IS NOT NULL AND btrim(provider_ref) <> ''
		  AND provider_fees_cents IS NOT NULL AND commission_cents IS NOT NULL
		  AND (reference_type IS NULL OR reference_type = 'order')
		  AND (reference_id IS NULL OR reference_id = $3)
		FOR UPDATE
	`, paymentID.UUID, shopID, orderID).Scan(&gross, &fees, &commission, &payinRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock adjudicated payment: %w", err)
	}
	if gross != in.AmountCents || gross <= 0 || gross%100 != 0 ||
		in.OutgoingFeeCap < 0 || in.OutgoingFeeCap%100 != 0 ||
		fees < 0 || fees >= gross || commission < 0 || commission > gross-fees {
		return nil, repository.ErrRefundResponsibilityReview
	}
	var hold uuid.NullUUID
	err = r.queryRowContext(ctx, "SELECT refund_hold_id FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE", orderID, shopID).Scan(&hold)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock adjudicated order: %w", err)
	}
	if hold.Valid {
		var existingID uuid.UUID
		err = r.queryRowContext(ctx, `
			SELECT id FROM payment_refunds WHERE id = $1 AND payment_id = $2 AND shop_id = $3
			  AND status = 'requested' AND amount_cents = $4
			  AND (provider_ref IS NULL OR provider_ref = '' OR provider_ref = $5)
			FOR UPDATE
		`, hold.UUID, paymentID.UUID, shopID, gross, payinRef).Scan(&existingID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, repository.ErrRefundRequestConflict
		}
		if err != nil {
			return nil, fmt.Errorf("lock existing refund request: %w", err)
		}
	}
	var state entity.DisputeStatus
	err = r.queryRowContext(ctx, `
		SELECT status FROM disputes WHERE id = $1 AND shop_id = $2 AND order_id = $3 AND payment_id = $4
		  AND status IN ('pending','under_review') FOR UPDATE NOWAIT
	`, in.DisputeID, shopID, orderID, paymentID.UUID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, adjudicationLockError(err)
	}
	// A cancelled finding is historical, not permission to start another
	// refund for the same dispute. Identical active replays retain the same ID.
	var priorID uuid.UUID
	err = r.queryRowContext(ctx, "SELECT refund_id FROM refund_merchant_fault_decisions WHERE dispute_id = $1", in.DisputeID).Scan(&priorID)
	if err == nil && (!hold.Valid || priorID != hold.UUID) {
		return nil, repository.ErrRefundFaultDecisionConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read prior dispute finding: %w", err)
	}
	var paidCount, escrowCount int
	err = r.queryRowContext(ctx, `
		SELECT (SELECT count(*) FROM payments WHERE order_id = $1 AND shop_id = $2
		          AND (reference_type IS NULL OR reference_type = 'order')
		          AND status IN ('success','partially_refunded','refunded')),
		       (SELECT count(*) FROM escrow_accounts WHERE order_id = $1 AND source_type = 'order')
	`, orderID, shopID).Scan(&paidCount, &escrowCount)
	if err != nil {
		return nil, fmt.Errorf("count adjudication funding sources: %w", err)
	}
	if paidCount != 1 || escrowCount != 1 {
		return nil, repository.ErrRefundResponsibilityReview
	}
	var total, released, escrowCommission int64
	var escrowStatus string
	err = r.queryRowContext(ctx, `
		SELECT total_amount_cents, released_amount_cents, commission_cents, status
		FROM escrow_accounts WHERE order_id = $1 AND source_type = 'order' FOR UPDATE NOWAIT
	`, orderID).Scan(&total, &released, &escrowCommission, &escrowStatus)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, repository.ErrRefundResponsibilityReview
		}
		return nil, adjudicationLockError(err)
	}
	if total != gross-fees || escrowCommission != commission ||
		!((escrowStatus == "disputed" && released == 0) ||
		  (escrowStatus == "released" && released == total-commission)) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if _, err := entity.QuoteMerchantFaultRefund(gross, fees, commission, gross, 0, in.OutgoingFeeCap, escrowStatus == "released"); err != nil {
		return nil, repository.ErrRefundResponsibilityReview
	}

	// Tenant identity derives exclusively from the locked dispute linkage.
	ctx = tenant.WithTenant(ctx, &entity.Shop{ID: shopID})
	refundID := hold.UUID
	if !hold.Valid {
		refundID = uuid.New()
		refund := &entity.PaymentRefund{
			ID: refundID, PaymentID: paymentID.UUID, ShopID: shopID, AmountCents: gross,
			Status: entity.PaymentRefundRequested, RequestedFull: true,
			Reason: "Administrative merchant-fault refund", IdempotencyKey: "dispute-refund-" + in.DisputeID.String(),
		}
		if err := r.CreatePaymentRefund(ctx, refund); err != nil {
			return nil, err
		}
	}
	decision := &entity.RefundMerchantFaultDecision{
		RefundID: refundID, PaymentID: paymentID.UUID, ShopID: shopID, DisputeID: in.DisputeID,
		DecidedBy: in.ActorID, AmountCents: gross, OutgoingFeeCap: in.OutgoingFeeCap,
		Reason: strings.TrimSpace(in.Reason), FeeBasis: strings.TrimSpace(in.FeeBasis),
	}
	if _, err := r.RecordRefundMerchantFaultDecision(ctx, decision); err != nil {
		return nil, err
	}
	if state == entity.DisputeStatusPending {
		result, err := r.execContext(ctx, "UPDATE disputes SET status = 'under_review', updated_at = NOW() WHERE id = $1 AND status = 'pending'", in.DisputeID)
		if err != nil {
			return nil, fmt.Errorf("advance adjudicated dispute to review: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			return nil, fmt.Errorf("unexpected adjudicated dispute update: rows=%d error=%v", n, err)
		}
	}
	return r.GetRefundDisputeAdjudication(ctx, in.DisputeID, in.ActorID)
}

func adjudicationLockError(err error) error {
	var pgErr *pq.Error
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return repository.ErrRefundRequestConflict
	}
	return fmt.Errorf("lock adjudication evidence: %w", err)
}

func (r *PaymentRepositoryPostgres) GetRefundDisputeAdjudication(ctx context.Context, disputeID, actorID uuid.UUID) (*repository.RefundDisputeAdjudication, error) {
	var allowed bool
	err := r.queryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND role IN ('admin','super_admin')
		  AND is_active AND status = 'active')
	`, actorID.String()).Scan(&allowed)
	if err != nil {
		return nil, fmt.Errorf("read adjudication admin authorization: %w", err)
	}
	if !allowed {
		return nil, repository.ErrRefundAdminRequired
	}
	var out repository.RefundDisputeAdjudication
	err = r.queryRowContext(ctx, `
		SELECT fd.dispute_id, fd.refund_id, fd.payment_id, fd.shop_id, fd.decided_by,
		       fd.reason, fd.fee_basis, fd.amount_cents, fd.outgoing_fee_cap_cents, fd.decided_at,
		       d.status, rf.status
		FROM refund_merchant_fault_decisions fd
		JOIN disputes d ON d.id = fd.dispute_id
		JOIN payment_refunds rf ON rf.id = fd.refund_id
		JOIN shops s ON s.id = fd.shop_id
		JOIN users u ON u.id = $2 AND u.is_active AND u.status = 'active' AND u.role IN ('admin','super_admin')
		WHERE fd.dispute_id = $1 AND s.owner_id <> u.id
	`, disputeID, actorID.String()).Scan(&out.DisputeID, &out.RefundID, &out.PaymentID, &out.ShopID, &out.DecidedBy,
		&out.Reason, &out.FeeBasis, &out.AmountCents, &out.OutgoingFeeCap, &out.DecidedAt, &out.DisputeStatus, &out.RefundStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundAdjudicationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read dispute refund adjudication: %w", err)
	}
	out.Resolution = "customer_wins"
	out.DispatchAllowed = false
	return &out, nil
}

// Internal guard for legacy dispute resolution. No finding contents are exposed.
func (r *PaymentRepositoryPostgres) HasActiveRefundDisputeAdjudication(ctx context.Context, disputeID uuid.UUID) (bool, error) {
	var active bool
	err := r.queryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM refund_merchant_fault_decisions fd
		  JOIN payment_refunds rf ON rf.id = fd.refund_id
		  WHERE fd.dispute_id = $1 AND rf.status <> 'cancelled')
	`, disputeID).Scan(&active)
	return active, err
}

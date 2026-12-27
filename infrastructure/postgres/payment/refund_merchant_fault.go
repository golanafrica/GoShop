package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (r *PaymentRepositoryPostgres) RecordRefundMerchantFaultDecision(ctx context.Context, d *entity.RefundMerchantFaultDecision) (*entity.RefundMerchantFaultDecision, error) {
	if (r.tx == nil && postgres.TxFromContext(ctx) == nil) || d == nil {
		return nil, fmt.Errorf("refund fault decision requires transaction and input")
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var admin string
	err = r.queryRowContext(ctx, `
		SELECT id FROM users WHERE id = $1 AND role IN ('admin','super_admin')
		  AND is_active = TRUE AND status = 'active' FOR SHARE
	`, d.DecidedBy.String()).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundAdminRequired
	}
	if err != nil {
		return nil, fmt.Errorf("lock refund deciding admin: %w", err)
	}

	// Lock in the same order as reservation/cancellation.
	var owner string
	err = r.queryRowContext(ctx, "SELECT owner_id FROM shops WHERE id = $1 FOR SHARE", shopID).Scan(&owner)
	if err != nil {
		return nil, fmt.Errorf("lock refund shop: %w", err)
	}
	if owner == admin {
		return nil, repository.ErrRefundAdminRequired
	}
	var orderID uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT order_id FROM payments WHERE id = $1 AND shop_id = $2
		  AND status = 'success' AND refunded_amount_cents = 0 FOR UPDATE
	`, d.PaymentID, shopID).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock payment for refund fault: %w", err)
	}
	var orderHold uuid.NullUUID
	err = r.queryRowContext(ctx, "SELECT refund_hold_id FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE", orderID, shopID).Scan(&orderHold)
	if err != nil || !orderHold.Valid || orderHold.UUID != d.RefundID {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("lock order for refund fault: %w", err)
		}
		return nil, repository.ErrRefundResponsibilityReview
	}
	var refundID uuid.UUID
	var amount int64
	err = r.queryRowContext(ctx, `
		SELECT id, amount_cents FROM payment_refunds WHERE id = $1 AND payment_id = $2 AND shop_id = $3
		  AND status = 'requested' FOR UPDATE
	`, d.RefundID, d.PaymentID, shopID).Scan(&refundID, &amount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock refund for fault decision: %w", err)
	}
	if amount != d.AmountCents {
		return nil, repository.ErrRefundResponsibilityReview
	}
	var disputeID uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT id FROM disputes WHERE id = $1 AND order_id = $2 AND payment_id = $3 AND shop_id = $4
		  AND status IN ('pending','under_review') FOR UPDATE NOWAIT
	`, d.DisputeID, orderID, d.PaymentID, shopID).Scan(&disputeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock open dispute for refund fault: %w", err)
	}

	var existing entity.RefundMerchantFaultDecision
	err = r.queryRowContext(ctx, `
		SELECT refund_id, payment_id, shop_id, dispute_id, decided_by, reason, fee_basis,
		       amount_cents, outgoing_fee_cap_cents, decided_at
		FROM refund_merchant_fault_decisions WHERE refund_id = $1
	`, d.RefundID).Scan(&existing.RefundID, &existing.PaymentID, &existing.ShopID,
		&existing.DisputeID, &existing.DecidedBy, &existing.Reason, &existing.FeeBasis,
		&existing.AmountCents, &existing.OutgoingFeeCap, &existing.DecidedAt)
	if err == nil {
		if existing.PaymentID != d.PaymentID || existing.ShopID.String() != shopID ||
			existing.DisputeID != d.DisputeID || existing.DecidedBy != d.DecidedBy ||
			existing.Reason != d.Reason || existing.FeeBasis != d.FeeBasis ||
			existing.AmountCents != d.AmountCents || existing.OutgoingFeeCap != d.OutgoingFeeCap {
			return nil, repository.ErrRefundFaultDecisionConflict
		}
		return &existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read refund fault decision: %w", err)
	}
	d.ShopID, err = uuid.Parse(shopID)
	if err != nil {
		return nil, fmt.Errorf("invalid tenant identity: %w", err)
	}
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_merchant_fault_decisions (
		  refund_id, payment_id, shop_id, dispute_id, decided_by, reason, fee_basis, amount_cents, outgoing_fee_cap_cents
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING decided_at
	`, d.RefundID, d.PaymentID, d.ShopID, d.DisputeID, d.DecidedBy.String(), d.Reason, d.FeeBasis, d.AmountCents, d.OutgoingFeeCap).Scan(&d.DecidedAt)
	if err != nil {
		var pgErr *pq.Error
		if errors.As(err, &pgErr) {
			if pgErr.Code == "23505" {
				return nil, repository.ErrRefundFaultDecisionConflict
			}
			if pgErr.Code == "23514" || pgErr.Code == "23503" {
				return nil, repository.ErrRefundResponsibilityReview
			}
			return nil, fmt.Errorf("insert refund fault decision: postgres code %s", pgErr.Code)
		}
		return nil, fmt.Errorf("insert refund fault decision: %w", err)
	}
	return d, nil
}

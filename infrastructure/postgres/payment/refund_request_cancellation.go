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

// CancelUnsubmittedRefundRequest releases only an unsent intent. Never use
// this operation for pending or reconciliation-required provider outcomes.
func (r *PaymentRepositoryPostgres) CancelUnsubmittedRefundRequest(ctx context.Context, paymentID, refundID uuid.UUID, ownerID *uuid.UUID) error {
	if r.tx == nil {
		return fmt.Errorf("refund cancellation requires a transaction")
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}
	// Public cancellation requires the current, active database owner.
	// Lock the ownership evidence until the same transaction commits.
	if ownerID != nil {
		var currentOwner uuid.UUID
		err := r.queryRowContext(ctx, `
			SELECT owner_id FROM shops WHERE id = $1 AND is_active = TRUE FOR SHARE
		`, shopID).Scan(&currentOwner)
		if errors.Is(err, sql.ErrNoRows) {
			return repository.ErrRefundOwnerRequired
		}
		if err != nil {
			return fmt.Errorf("verify refund cancellation owner: %w", err)
		}
		if currentOwner != *ownerID {
			return repository.ErrRefundOwnerRequired
		}
	}
	var orderID, referenceType, referenceID sql.NullString
	err = r.queryRowContext(ctx, `
		SELECT order_id::text, reference_type, reference_id::text
		FROM payments WHERE id = $1 AND shop_id = $2 FOR UPDATE
	`, paymentID, shopID).Scan(&orderID, &referenceType, &referenceID)
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrPaymentNotFound
	}
	if err != nil {
		return fmt.Errorf("lock payment for refund cancellation: %w", err)
	}
	// Use the same payment -> order -> refund lock order as intent creation.
	var lockedOrder string
	if orderID.Valid && (!referenceType.Valid || referenceType.String == "order") &&
		(!referenceID.Valid || referenceID.String == orderID.String) {
		err = r.queryRowContext(ctx, `
			SELECT id::text FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE
		`, orderID.String, shopID).Scan(&lockedOrder)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("lock order for refund cancellation: %w", err)
		}
	}
	var status entity.PaymentRefundStatus
	err = r.queryRowContext(ctx, `
		SELECT status FROM payment_refunds
		WHERE id = $1 AND payment_id = $2 AND shop_id = $3 FOR UPDATE
	`, refundID, paymentID, shopID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrRefundRequestConflict
	}
	if err != nil {
		return fmt.Errorf("lock refund intent: %w", err)
	}
	if status == entity.PaymentRefundCancelled {
		return nil
	}
	if status != entity.PaymentRefundRequested {
		return repository.ErrRefundRequestConflict
	}
	if ownerID != nil {
		var faultDecided bool
		if err := r.queryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM refund_merchant_fault_decisions WHERE refund_id = $1)
		`, refundID).Scan(&faultDecided); err != nil {
			return fmt.Errorf("check refund fault decision before cancellation: %w", err)
		}
		if faultDecided {
			return repository.ErrRefundResponsibilityReview
		}
	}
	// The refund row is already locked. A durable uncertainty marker is
	// not evidence that submission failed, even after a restart or expiry.
	var claimStatus string
	err = r.queryRowContext(ctx, `
		SELECT status FROM refund_payout_dispatch_claims
		WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 FOR UPDATE
	`, refundID, paymentID, shopID).Scan(&claimStatus)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lock refund payout claim: %w", err)
	}
	if err == nil {
		if claimStatus == entity.RefundPayoutClaimUncertain {
			return repository.ErrRefundDispatchUncertain
		}
		if claimStatus != entity.RefundPayoutClaimPrepared {
			return repository.ErrRefundDispatchClaimReview
		}
		result, err := r.execContext(ctx, `
			UPDATE refund_payout_dispatch_claims SET status = 'cancelled_unsubmitted'
			WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND status = 'prepared'
		`, refundID, paymentID, shopID)
		if err != nil {
			return refundDispatchClaimError(err)
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			return repository.ErrRefundDispatchClaimReview
		}
	}
	// Release only this refund's dedicated merchant principal hold. The
	// reservation trigger updates the wallet in the same transaction.
	if _, err := r.execContext(ctx, `
		UPDATE refund_principal_reservations SET status = 'released', released_at = NOW(), released_by = $4
		WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND status = 'reserved'
	`, refundID, paymentID, shopID, ownerID); err != nil {
		return fmt.Errorf("release refund principal hold: %w", err)
	}
	res, err := r.execContext(ctx, `
		UPDATE payment_refunds SET status = 'cancelled', cancelled_at = NOW(), cancelled_by = $4, updated_at = NOW()
		WHERE id = $1 AND payment_id = $2 AND shop_id = $3 AND status = 'requested'
	`, refundID, paymentID, shopID, ownerID)
	if err != nil {
		return fmt.Errorf("cancel unsubmitted refund: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("cancel refund rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("cancel refund affected %d rows", n)
	}
	if lockedOrder != "" {
		// Conditional clear: never remove a different refund's hold.
		// The database trigger also checks that this intent is cancelled.
		if _, err := r.execContext(ctx, `
			UPDATE orders SET refund_hold_id = NULL
			WHERE id = $1 AND shop_id = $2 AND refund_hold_id = $3
		`, lockedOrder, shopID, refundID); err != nil {
			return fmt.Errorf("clear cancelled refund hold: %w", err)
		}
	}
	return nil
}

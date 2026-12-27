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
)

// ReserveRefundPrincipal locks ownership, payment, order, refund, escrow and
// wallet before computing a fresh quote. The AFTER INSERT trigger records the
// dedicated wallet hold in the same transaction as the reservation.
func (r *PaymentRepositoryPostgres) ReserveRefundPrincipal(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPrincipalReservation, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund principal reservation requires a transaction")
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var currentOwner uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT owner_id FROM shops WHERE id = $1 AND is_active = TRUE FOR SHARE
	`, shopID).Scan(&currentOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundOwnerRequired
	}
	if err != nil {
		return nil, fmt.Errorf("lock refund principal ownership: %w", err)
	}
	if currentOwner != ownerID {
		return nil, repository.ErrRefundOwnerRequired
	}

	var orderID, referenceType, referenceID sql.NullString
	err = r.queryRowContext(ctx, `
		SELECT order_id::text, reference_type, reference_id::text
		FROM payments WHERE id = $1 AND shop_id = $2 FOR UPDATE
	`, paymentID, shopID).Scan(&orderID, &referenceType, &referenceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrPaymentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock payment for principal reservation: %w", err)
	}
	if !orderID.Valid || (referenceType.Valid && referenceType.String != "order") ||
		(referenceID.Valid && referenceID.String != orderID.String) {
		return nil, repository.ErrRefundPrincipalReview
	}
	var hold uuid.NullUUID
	err = r.queryRowContext(ctx, `
		SELECT refund_hold_id FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE
	`, orderID.String, shopID).Scan(&hold)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundPrincipalReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock order for principal reservation: %w", err)
	}
	if !hold.Valid || hold.UUID != refundID {
		return nil, repository.ErrRefundPrincipalReview
	}
	var refundStatus entity.PaymentRefundStatus
	err = r.queryRowContext(ctx, `
		SELECT status FROM payment_refunds WHERE id = $1 AND payment_id = $2 AND shop_id = $3 FOR UPDATE
	`, refundID, paymentID, shopID).Scan(&refundStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundRequestNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock refund for principal reservation: %w", err)
	}
	if refundStatus != entity.PaymentRefundRequested {
		return nil, repository.ErrRefundRequestConflict
	}

	// Lock the matching open dispute before using its immutable fault decision.
	var disputeID uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT d.id FROM refund_merchant_fault_decisions fd JOIN disputes d ON d.id = fd.dispute_id
		WHERE fd.refund_id = $1 AND fd.payment_id = $2 AND fd.shop_id = $3
		  AND d.order_id = $4 AND d.payment_id = $2 AND d.shop_id = $3
		  AND d.status IN ('pending','under_review') FOR SHARE OF d, fd NOWAIT
	`, refundID, paymentID, shopID, orderID.String).Scan(&disputeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrRefundResponsibilityReview
	}
	if err != nil {
		return nil, fmt.Errorf("lock merchant fault decision: %w", err)
	}

	// Escrow settlement may already lock the escrow before its order trigger.
	// NOWAIT fails closed instead of waiting in the reverse lock order.
	rows, err := r.queryContext(ctx, `
		SELECT id FROM escrow_accounts WHERE source_type = 'order' AND order_id = $1 FOR UPDATE NOWAIT
	`, orderID.String)
	if err != nil {
		return nil, fmt.Errorf("lock refund principal escrow: %w", err)
	}
	defer rows.Close()
	var escrowID uuid.UUID
	count := 0
	for rows.Next() {
		count++
		if err := rows.Scan(&escrowID); err != nil {
			return nil, fmt.Errorf("scan refund principal escrow: %w", err)
		}
	}
	rowsErr := rows.Err()
	closeErr := rows.Close()
	if rowsErr != nil || closeErr != nil {
		return nil, fmt.Errorf("read refund principal escrow: %w", errors.Join(rowsErr, closeErr))
	}
	if count != 1 {
		return nil, repository.ErrRefundPrincipalReview
	}

	// A wallet may legitimately not exist for an escrow-only refund.
	// If the quote needs a merchant contribution, the available check
	// and the database trigger both reject missing or insufficient funds.
	var walletShop uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT shop_id FROM merchant_wallets WHERE shop_id = $1 FOR UPDATE
	`, shopID).Scan(&walletShop)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lock merchant wallet for refund principal: %w", err)
	}

	s, err := r.FindRefundRequestSnapshot(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if s == nil || !s.FaultApproved || !s.MatchedOrder || !s.OwnHold || s.PaidPaymentCount != 1 || s.EscrowCount != 1 ||
		!s.StoredFeeAndCommission || s.PaymentStatus != entity.PaymentStatusSuccess ||
		s.PreviouslyRefunded != 0 || s.Gross <= 0 || s.ProviderFees < 0 || s.ProviderFees > s.Gross ||
		s.EscrowTotal != s.Gross-s.ProviderFees || s.EscrowCommission != s.PaymentCommission ||
		s.EscrowCommission < 0 || s.EscrowCommission > s.EscrowTotal ||
		s.Refund.Status != entity.PaymentRefundRequested {
		return nil, repository.ErrRefundPrincipalReview
	}
	released := s.EscrowStatus == entity.EscrowAccountFullyReleased
	if released {
		// Previously released funds are not reusable escrow. The merchant
		// must reserve the full approved principal plus outgoing fee ceiling.
		if s.EscrowReleased != s.EscrowTotal-s.EscrowCommission ||
			s.Refund.FundingStatus != entity.RefundFundingReviewRequired || s.Refund.ProtectedEscrowCents != 0 {
			return nil, repository.ErrRefundPrincipalReview
		}
	} else if (s.EscrowStatus != entity.EscrowAccountFundsHeld && s.EscrowStatus != entity.EscrowAccountDisputed) ||
		s.EscrowReleased != 0 || s.Refund.FundingStatus != entity.RefundFundingEscrowProtected ||
		s.Refund.ProtectedEscrowCents != s.EscrowTotal {
		return nil, repository.ErrRefundPrincipalReview
	}
	available := entity.RefundMerchantAvailable(s.MerchantBalance, s.MerchantHeld, s.MerchantDebt, s.MerchantFrozen)
	quote, err := entity.QuoteMerchantFaultRefund(s.Gross, s.ProviderFees, s.EscrowCommission, s.Refund.AmountCents, available, s.FaultOutgoingFeeCap, released)
	if err != nil || quote.PlatformContributionCents != 0 {
		return nil, repository.ErrRefundPrincipalReview
	}
	oID, err := uuid.Parse(orderID.String)
	if err != nil {
		return nil, fmt.Errorf("invalid locked order identity: %w", err)
	}
	expected := &entity.RefundPrincipalReservation{
		RefundID: refundID, PaymentID: paymentID, OrderID: oID, EscrowID: escrowID,
		ShopID: s.Refund.ShopID, PrincipalCents: quote.CustomerRefundCents,
		EscrowContributionCents: quote.EscrowContributionCents, MerchantHoldCents: quote.MerchantWalletContributionCents,
		MerchantFeeHoldCents: s.FaultOutgoingFeeCap, EscrowAlreadyReleased: released, FaultDecisionID: uuid.NullUUID{UUID: refundID, Valid: true},
		GrossCents: s.Gross, OriginalFeesCents: s.ProviderFees, OriginalCommissionCents: s.EscrowCommission,
		CommissionReversalCents: quote.CommissionReversalCents, Status: "reserved", ReservedBy: ownerID,
	}
	var existing entity.RefundPrincipalReservation
	err = r.queryRowContext(ctx, `
		SELECT refund_id, payment_id, order_id, escrow_id, shop_id, principal_cents,
		       escrow_contribution_cents, merchant_hold_cents, gross_cents, original_fees_cents,
		       original_commission_cents, commission_reversal_cents, status, reserved_by, reserved_at,
		       merchant_fee_hold_cents, fault_decision_id, escrow_already_released
		FROM refund_principal_reservations WHERE refund_id = $1
	`, refundID).Scan(&existing.RefundID, &existing.PaymentID, &existing.OrderID, &existing.EscrowID,
		&existing.ShopID, &existing.PrincipalCents, &existing.EscrowContributionCents, &existing.MerchantHoldCents,
		&existing.GrossCents, &existing.OriginalFeesCents, &existing.OriginalCommissionCents,
		&existing.CommissionReversalCents, &existing.Status, &existing.ReservedBy, &existing.ReservedAt,
		&existing.MerchantFeeHoldCents, &existing.FaultDecisionID, &existing.EscrowAlreadyReleased)
	if err == nil {
		if existing.Status != "reserved" || existing.PaymentID != expected.PaymentID ||
			existing.OrderID != expected.OrderID || existing.EscrowID != expected.EscrowID ||
			existing.ShopID != expected.ShopID || existing.PrincipalCents != expected.PrincipalCents ||
			existing.EscrowContributionCents != expected.EscrowContributionCents ||
			existing.MerchantHoldCents != expected.MerchantHoldCents ||
			existing.EscrowAlreadyReleased != expected.EscrowAlreadyReleased ||
			existing.MerchantFeeHoldCents != expected.MerchantFeeHoldCents || existing.FaultDecisionID != expected.FaultDecisionID ||
			existing.GrossCents != expected.GrossCents || existing.OriginalFeesCents != expected.OriginalFeesCents ||
			existing.OriginalCommissionCents != expected.OriginalCommissionCents ||
			existing.CommissionReversalCents != expected.CommissionReversalCents {
			return nil, repository.ErrRefundPrincipalReview
		}
		// Replay does not re-apply the existing hold, even if the free
		// balance now excludes those already reserved funds.
		return &existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read existing refund principal reservation: %w", err)
	}
	if quote.MerchantShortfallCents > 0 {
		return nil, repository.ErrRefundPrincipalInsufficient
	}
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_principal_reservations (
		  refund_id, payment_id, order_id, escrow_id, shop_id, principal_cents,
		  escrow_contribution_cents, merchant_hold_cents, gross_cents, original_fees_cents,
		  original_commission_cents, commission_reversal_cents, status, reserved_by,
		  merchant_fee_hold_cents, fault_decision_id, escrow_already_released
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'reserved',$13,$14,$15,$16)
		RETURNING reserved_at
	`, expected.RefundID, expected.PaymentID, expected.OrderID, expected.EscrowID, expected.ShopID,
		expected.PrincipalCents, expected.EscrowContributionCents, expected.MerchantHoldCents, expected.GrossCents,
		expected.OriginalFeesCents, expected.OriginalCommissionCents, expected.CommissionReversalCents, ownerID, expected.MerchantFeeHoldCents, refundID, released).Scan(&expected.ReservedAt)
	if err != nil {
		return nil, fmt.Errorf("insert refund principal reservation: %w", err)
	}
	return expected, nil
}

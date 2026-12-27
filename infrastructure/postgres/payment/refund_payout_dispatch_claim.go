package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (r *PaymentRepositoryPostgres) lockRefundForDispatchClaim(ctx context.Context, paymentID, refundID uuid.UUID, shopID string) error {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return fmt.Errorf("refund payout fence requires a transaction")
	}
	var locked uuid.UUID
	err := r.queryRowContext(ctx, `
		SELECT id FROM payment_refunds WHERE id = $1 AND payment_id = $2 AND shop_id = $3
		  AND status = 'requested' FOR UPDATE NOWAIT
	`, refundID, paymentID, shopID).Scan(&locked)
	if err != nil {
		return refundDispatchClaimError(err)
	}
	return nil
}

// Consume a fresh hypothetical guarantee exactly once, in a transaction.
// The migration independently revalidates and locks the current local facts.
func (r *PaymentRepositoryPostgres) CreateRefundPayoutDispatchClaim(ctx context.Context, snapshot entity.RefundPayoutPreflightSnapshot, ownerID uuid.UUID, guarantee entity.RefundPayoutProviderGuarantee) (*entity.RefundPayoutDispatchClaim, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	i := snapshot.Identity
	if ownerID == uuid.Nil || i.PreparedBy != ownerID || i.ShopID.String() != shopID || i.Scope.Environment != "sandbox" ||
		!snapshot.AssessProviderGuarantees(&guarantee, time.Now().UTC()).ProviderGuaranteesVerified {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	if err := r.lockRefundForDispatchClaim(ctx, i.PaymentID, i.RefundID, shopID); err != nil {
		return nil, err
	}
	var exists bool
	if err := r.queryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM refund_payout_dispatch_claims WHERE refund_id = $1)`, i.RefundID).Scan(&exists); err != nil {
		return nil, refundDispatchClaimError(err)
	}
	if exists {
		return nil, repository.ErrRefundDispatchClaimExists
	}
	after, err := r.LoadRefundPayoutPreflightSnapshot(ctx, i.PaymentID, i.RefundID, ownerID)
	if err != nil {
		return nil, err
	}
	if after == nil || *after != snapshot || !after.AssessProviderGuarantees(&guarantee, time.Now().UTC()).ProviderGuaranteesVerified {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	out := &entity.RefundPayoutDispatchClaim{ID: uuid.New(), RefundID: i.RefundID, PaymentID: i.PaymentID, ShopID: i.ShopID, Status: entity.RefundPayoutClaimPrepared}
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_payout_dispatch_claims (
		  refund_id, claim_id, payment_id, shop_id, claimed_by, local_reference,
		  environment, organization_id, project_id, payment_method, currency, principal_cents,
		  approved_fee_cap_cents, guaranteed_fee_ceiling_cents, exclusively_reserved_debit_cents,
		  fee_guarantee_id, liquidity_guarantee_id, guarantee_observed_at, guarantee_valid_until,
		  payin_observed_at, payin_recorded_at, identity_prepared_at, principal_reserved_at, status
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,'prepared')
		RETURNING claimed_at
	`, i.RefundID, out.ID, i.PaymentID, shopID, ownerID, i.LocalReference, i.Scope.Environment,
		i.Scope.OrganizationID, i.Scope.ProjectID, i.Scope.PaymentMethod, i.Currency, i.AmountCents,
		snapshot.FeeCapCents, *guarantee.GuaranteedFeeCeilingCents, *guarantee.ExclusivelyReservedDebitCents,
		guarantee.FeeGuaranteeID, guarantee.LiquidityGuaranteeID,
		guarantee.ObservedAt.UTC().Truncate(time.Microsecond), guarantee.ValidUntil.UTC().Truncate(time.Microsecond),
		snapshot.PayinObservedAt, snapshot.PayinRecordedAt, i.PreparedAt, snapshot.ReservedAt).Scan(&out.ClaimedAt)
	if err != nil {
		return nil, refundDispatchClaimError(err)
	}
	return out, nil
}

// Persist the ambiguity fence BEFORE a future external submission. No
// replay success is returned, no provider request is issued, and the
// transaction owner must commit before treating the fence as durable.
func (r *PaymentRepositoryPostgres) MarkRefundPayoutSubmissionUncertain(ctx context.Context, paymentID, refundID, claimID, ownerID uuid.UUID) (*entity.RefundPayoutDispatchClaim, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if ownerID == uuid.Nil || claimID == uuid.Nil {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	if err := r.lockRefundForDispatchClaim(ctx, paymentID, refundID, shopID); err != nil {
		return nil, err
	}
	var current string
	err = r.queryRowContext(ctx, `
		SELECT status FROM refund_payout_dispatch_claims WHERE refund_id = $1 AND payment_id = $2
		  AND shop_id = $3 AND claim_id = $4 AND claimed_by = $5 FOR UPDATE NOWAIT
	`, refundID, paymentID, shopID, claimID, ownerID).Scan(&current)
	if err != nil {
		return nil, refundDispatchClaimError(err)
	}
	if current == entity.RefundPayoutClaimUncertain {
		return nil, repository.ErrRefundDispatchUncertain
	}
	if current != entity.RefundPayoutClaimPrepared {
		return nil, repository.ErrRefundDispatchClaimReview
	}
	out := &entity.RefundPayoutDispatchClaim{ID: claimID, RefundID: refundID, PaymentID: paymentID, ShopID: uuid.MustParse(shopID), Status: entity.RefundPayoutClaimUncertain}
	var started time.Time
	err = r.queryRowContext(ctx, `
		UPDATE refund_payout_dispatch_claims SET status = 'submission_uncertain'
		WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND claim_id = $4
		  AND claimed_by = $5 AND status = 'prepared' AND environment = 'sandbox'
		RETURNING claimed_at, submission_started_at
	`, refundID, paymentID, shopID, claimID, ownerID).Scan(&out.ClaimedAt, &started)
	if err != nil {
		return nil, refundDispatchClaimError(err)
	}
	out.SubmissionStartedAt = &started
	return out, nil
}

func refundDispatchClaimError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrRefundDispatchClaimReview
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return repository.ErrRefundDispatchClaimExists
		case "23514", "23503", "55P03", "40001", "40P01":
			return repository.ErrRefundDispatchClaimReview
		default:
			return fmt.Errorf("refund payout fence: postgres code %s", pgErr.Code)
		}
	}
	return fmt.Errorf("refund payout fence: %w", err)
}

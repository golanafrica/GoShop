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

// Deliberately independent of current owner and live funding eligibility:
// a quarantine must be recoverable after expiry, freeze or ownership change.
// This API is internal, tenant-bound and never exposed as a merchant action.
func (r *PaymentRepositoryPostgres) LoadRefundPayoutOutcomeExpectation(ctx context.Context, paymentID, refundID, claimID uuid.UUID) (*entity.RefundPayoutOutcomeExpectation, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	var x entity.RefundPayoutOutcomeExpectation
	err = r.queryRowContext(ctx, `
		SELECT c.refund_id,c.payment_id,c.shop_id,c.claim_id,c.local_reference,c.environment,
		       c.organization_id,c.project_id,c.payment_method,c.currency,pi.dest_number,
		       c.principal_cents,c.guaranteed_fee_ceiling_cents,c.submission_started_at,
		       COALESCE(b.provider_payout_id,'')
		FROM refund_payout_dispatch_claims c
		JOIN payment_refunds rf ON rf.id = c.refund_id AND rf.payment_id = c.payment_id AND rf.shop_id = c.shop_id
		JOIN refund_payout_identities pi ON pi.refund_id = c.refund_id AND pi.payment_id = c.payment_id AND pi.shop_id = c.shop_id
		LEFT JOIN refund_payout_outcome_bindings b ON b.refund_id = c.refund_id AND b.claim_id = c.claim_id
		WHERE c.refund_id = $1 AND c.payment_id = $2 AND c.shop_id = $3 AND c.claim_id = $4
		  AND c.status = 'submission_uncertain' AND c.environment = 'sandbox' AND rf.status = 'requested'
	`, refundID,paymentID,shopID,claimID).Scan(&x.RefundID,&x.PaymentID,&x.ShopID,&x.ClaimID,&x.LocalReference,
		&x.Scope.Environment,&x.Scope.OrganizationID,&x.Scope.ProjectID,&x.Scope.PaymentMethod,&x.Currency,
		&x.Destination,&x.PrincipalCents,&x.GuaranteedFeeCeilingCents,&x.SubmissionStartedAt,&x.ProviderPayoutID)
	if err != nil {
		return nil, refundPayoutOutcomeError(err)
	}
	if !x.Valid() {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	return &x, nil
}

func (r *PaymentRepositoryPostgres) RecordRefundPayoutOutcome(ctx context.Context, before entity.RefundPayoutOutcomeExpectation, got entity.RefundPayoutOutcomeObservation) (*entity.RefundPayoutOutcomeReview, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund payout outcome capture requires a transaction")
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if before.ShopID.String() != shopID || !before.Matches(got, time.Now().UTC()) {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	got.ObservedAt = got.ObservedAt.UTC().Truncate(time.Microsecond)
	if err := r.lockRefundForDispatchClaim(ctx,before.PaymentID,before.RefundID,shopID); err != nil {
		return nil, err
	}
	after, err := r.LoadRefundPayoutOutcomeExpectation(ctx,before.PaymentID,before.RefundID,before.ClaimID)
	if err != nil {
		return nil, err
	}
	if after == nil {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	// A concurrent reader may have bound exactly the same payout ID.
	// A different ID is never overwritten or treated as a new attempt.
	if after.ProviderPayoutID != "" && after.ProviderPayoutID != got.ProviderPayoutID {
		return nil, repository.ErrRefundPayoutOutcomeIdentityConflict
	}
	compare := *after
	compare.ProviderPayoutID = before.ProviderPayoutID
	if compare != before || !after.Matches(got,time.Now().UTC()) {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	if after.ProviderPayoutID == "" {
		_, err = r.execContext(ctx, `
			INSERT INTO refund_payout_outcome_bindings (refund_id,claim_id,payment_id,shop_id,local_reference,
			  environment,organization_id,project_id,payment_method,currency,principal_cents,provider_payout_id)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		`,after.RefundID,after.ClaimID,after.PaymentID,shopID,after.LocalReference,after.Scope.Environment,
			after.Scope.OrganizationID,after.Scope.ProjectID,after.Scope.PaymentMethod,after.Currency,
			after.PrincipalCents,got.ProviderPayoutID)
		if err != nil {
			return nil, refundPayoutOutcomeError(err)
		}
	}
	// Immutable fact identity includes status and actual fee/recredit.
	// Exact repeats are idempotent; opposite outcomes or changed amounts
	// are additional facts, never last-write-wins.
	_, err = r.execContext(ctx, `
		INSERT INTO refund_payout_outcome_observations (id,refund_id,provider_status,outgoing_fee_cents,recredited_cents,observed_at)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (refund_id, provider_status, outgoing_fee_cents, (COALESCE(recredited_cents, -1))) DO NOTHING
	`,uuid.New(),after.RefundID,got.Status,got.OutgoingFeeCents,got.RecreditedCents,got.ObservedAt)
	if err != nil {
		return nil, refundPayoutOutcomeError(err)
	}
	var review entity.RefundPayoutOutcomeReview
	err = r.queryRowContext(ctx, `
		SELECT outcome_status,fee_anomaly,recredit_anomaly,full_recredit_observed,fact_count
		FROM refund_payout_outcome_review WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3
	`,after.RefundID,after.PaymentID,shopID).Scan(&review.Status,&review.FeeAnomaly,&review.RecreditAnomaly,&review.FullRecreditObserved,&review.FactCount)
	if err != nil {
		return nil, refundPayoutOutcomeError(err)
	}
	if review.FactCount < 1 {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	return &review,nil
}

func refundPayoutOutcomeError(err error) error {
	if errors.Is(err,sql.ErrNoRows) {
		return repository.ErrRefundPayoutOutcomeReview
	}
	var pgErr *pq.Error
	if errors.As(err,&pgErr) {
		switch pgErr.Code {
		case "23505":
			return repository.ErrRefundPayoutOutcomeIdentityConflict
		case "23514","23503","55P03","40001","40P01":
			return repository.ErrRefundPayoutOutcomeReview
		default:
			return fmt.Errorf("refund payout outcome: postgres code %s",pgErr.Code)
		}
	}
	return fmt.Errorf("refund payout outcome: %w",err)
}

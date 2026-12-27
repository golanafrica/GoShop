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

// RecordRefundPayinEvidence must be called after the network read, in a
// short transaction. The trigger locks and revalidates all local evidence
// and the wallet, including direct SQL writes. An existing proof can only
// receive another successful observation of the exact same facts.
func (r *PaymentRepositoryPostgres) RecordRefundPayinEvidence(ctx context.Context, before entity.RefundPayinExpectation, ownerID uuid.UUID, got entity.RefundPayinEvidence) (*entity.RefundPayinEvidence, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund pay-in capture requires a transaction")
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	i := before.Identity
	if i.ShopID.String() != shopID || i.PreparedBy != ownerID || before.ValidateObservation(got, time.Now().UTC()) != nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	// PostgreSQL timestamps have microsecond precision. Normalize once to
	// make the observation key and its exact replay deterministic.
	got.ObservedAt = got.ObservedAt.UTC().Truncate(time.Microsecond)

	var locked uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT id FROM payment_refunds WHERE id = $1 AND payment_id = $2 AND shop_id = $3
		  AND status = 'requested' FOR UPDATE NOWAIT
	`, i.RefundID, i.PaymentID, shopID).Scan(&locked)
	if err != nil {
		return nil, payinCaptureError(err)
	}
	after, err := r.LoadRefundPayinExpectation(ctx, i.PaymentID, i.RefundID, ownerID)
	if err != nil {
		return nil, err
	}
	if after == nil || *after != before {
		return nil, repository.ErrRefundPayinEvidenceReview
	}

	// The immutable canonical record may already exist. Unique constraints
	// also prohibit two refund IDs from claiming the same scoped provider
	// transaction or payment intent (including cancelled historical cases).
	_, err = r.execContext(ctx, `
		INSERT INTO refund_payin_evidence (
		  refund_id, payment_id, shop_id, verified_by, transaction_id, payment_intent_id,
		  environment, organization_id, payin_project_id, net_cents, fees_cents, gross_cents,
		  prepared_at, reserved_at, first_observed_at
		)
		SELECT v.refund_id, v.payment_id, v.shop_id, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12,
		       v.prepared_at, v.reserved_at, $13
		FROM refund_payin_eligible_context v
		WHERE v.refund_id = $1 AND v.payment_id = $2 AND v.shop_id = $3 AND v.current_owner = $4::uuid::text
		ON CONFLICT (refund_id) DO NOTHING
	`, i.RefundID, i.PaymentID, shopID, ownerID, got.TransactionID, got.PaymentIntentID,
		got.Environment, got.OrganizationID, got.PayinProjectID, got.NetCents, got.FeesCents, got.GrossCents, got.ObservedAt)
	if err != nil {
		return nil, payinCaptureError(err)
	}
	var matched bool
	err = r.queryRowContext(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM refund_payin_evidence e
		  WHERE e.refund_id = $1 AND e.payment_id = $2 AND e.shop_id = $3 AND e.verified_by = $4
		    AND e.transaction_id = $5 AND e.payment_intent_id = $6
		    AND e.environment = $7 AND e.organization_id = $8 AND e.payin_project_id = $9
		    AND e.net_cents = $10 AND e.fees_cents = $11 AND e.gross_cents = $12
		    AND e.prepared_at = $13
		)
	`, i.RefundID, i.PaymentID, shopID, ownerID, got.TransactionID, got.PaymentIntentID,
		got.Environment, got.OrganizationID, got.PayinProjectID, got.NetCents, got.FeesCents, got.GrossCents, i.PreparedAt).Scan(&matched)
	if err != nil {
		return nil, payinCaptureError(err)
	}
	if !matched {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	// The observation trigger repeats the locked current-context validation,
	// even when the canonical evidence insert was an idempotent replay.
	_, err = r.execContext(ctx, `
		INSERT INTO refund_payin_observations (refund_id, observed_at)
		VALUES ($1,$2) ON CONFLICT (refund_id, observed_at) DO NOTHING
	`, i.RefundID, got.ObservedAt)
	if err != nil {
		return nil, payinCaptureError(err)
	}
	err = r.queryRowContext(ctx, `
		SELECT recorded_at FROM refund_payin_observations WHERE refund_id = $1 AND observed_at = $2
	`, i.RefundID, got.ObservedAt).Scan(&got.RecordedAt)
	if err != nil {
		return nil, payinCaptureError(err)
	}
	return &got, nil
}

func payinCaptureError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrRefundPayinEvidenceReview
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505", "23514", "23503", "55P03":
			return repository.ErrRefundPayinEvidenceReview
		default:
			return fmt.Errorf("record refund pay-in evidence: postgres code %s", pgErr.Code)
		}
	}
	return fmt.Errorf("record refund pay-in evidence: %w", err)
}

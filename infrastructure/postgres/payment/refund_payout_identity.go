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

func (r *PaymentRepositoryPostgres) PrepareRefundPayoutIdentity(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, scope entity.RefundPayoutScope) (*entity.RefundPayoutIdentity, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund payout identity requires a transaction")
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if err := scope.Validate(); err != nil {
		return nil, repository.ErrRefundPayoutIdentityReview
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	// Require an existing hold, never create one as a side effect of
	// identity preparation. ReserveRefundPrincipal then revalidates it under
	// the canonical shop -> payment -> order -> refund -> escrow -> wallet locks.
	var reserved bool
	err = r.queryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM refund_principal_reservations
		  WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3 AND status = 'reserved')
	`, refundID, paymentID, shopID).Scan(&reserved)
	if err != nil {
		return nil, fmt.Errorf("read refund reservation existence: %w", err)
	}
	if !reserved {
		return nil, repository.ErrRefundPayoutIdentityReview
	}
	hold, err := r.ReserveRefundPrincipal(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	var provider entity.PaymentProvider
	var currency entity.Currency
	var payinRef, number, phone, source, legacyRef sql.NullString
	var seedFallback bool
	err = r.queryRowContext(ctx, `
		SELECT p.provider, p.currency, p.provider_ref, p.metadata->>'customer_number',
		       p.customer_phone, p.metadata->>'payment_source', rf.provider_ref,
		       COALESCE(p.metadata->>'seed_fallback', 'false') <> 'false'
		FROM payments p JOIN payment_refunds rf ON rf.payment_id = p.id AND rf.shop_id = p.shop_id
		WHERE p.id = $1 AND p.shop_id = $2 AND rf.id = $3
	`, paymentID, shopID, refundID).Scan(&provider, &currency, &payinRef, &number, &phone, &source, &legacyRef, &seedFallback)
	if err != nil {
		return nil, fmt.Errorf("read original pay-in identity: %w", err)
	}
	if provider != entity.ProviderYengaPay || currency != entity.CurrencyXOF ||
		seedFallback || !payinRef.Valid || !entity.ValidOriginalRefundPayinRef(payinRef.String) ||
		(legacyRef.Valid && legacyRef.String != "" && legacyRef.String != payinRef.String) ||
		!number.Valid || !phone.Valid || !source.Valid {
		return nil, repository.ErrRefundPayoutIdentityReview
	}
	dest, err := entity.RefundPayoutCandidate(number.String, phone.String, source.String)
	if err != nil {
		return nil, repository.ErrRefundPayoutIdentityReview
	}
	want := &entity.RefundPayoutIdentity{
		RefundID: refundID, PaymentID: paymentID, ShopID: hold.ShopID,
		LocalReference: entity.RefundPayoutLocalReference(refundID),
		Scope: scope, AmountCents: hold.PrincipalCents, Currency: currency,
		OriginalPayinRef: payinRef.String, PayinSource: source.String,
		DestNumber: dest, PreparedBy: ownerID,
	}

	var existing entity.RefundPayoutIdentity
	var payoutID sql.NullString
	err = r.queryRowContext(ctx, `
		SELECT refund_id, payment_id, shop_id, local_reference, environment,
		       organization_id, project_id, payment_method, amount_cents,
		       currency, original_payin_ref, payin_source, dest_number,
		       provider_payout_id, prepared_by, prepared_at
		FROM refund_payout_identities WHERE refund_id = $1 AND payment_id = $2 AND shop_id = $3
	`, refundID, paymentID, shopID).Scan(&existing.RefundID, &existing.PaymentID, &existing.ShopID,
		&existing.LocalReference, &existing.Scope.Environment, &existing.Scope.OrganizationID, &existing.Scope.ProjectID,
		&existing.Scope.PaymentMethod, &existing.AmountCents, &existing.Currency, &existing.OriginalPayinRef,
		&existing.PayinSource, &existing.DestNumber, &payoutID, &existing.PreparedBy, &existing.PreparedAt)
	if err == nil {
		if payoutID.Valid || existing.LocalReference != want.LocalReference ||
			existing.Scope != want.Scope || existing.AmountCents != want.AmountCents ||
			existing.Currency != want.Currency || existing.OriginalPayinRef != want.OriginalPayinRef ||
			existing.PayinSource != want.PayinSource || existing.DestNumber != want.DestNumber {
			return nil, repository.ErrRefundPayoutIdentityConflict
		}
		return &existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read refund payout identity: %w", err)
	}
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_payout_identities (
		  refund_id, payment_id, shop_id, local_reference, environment,
		  organization_id, project_id, payment_method, amount_cents, currency,
		  original_payin_ref, payin_source, dest_number, prepared_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING prepared_at
	`, want.RefundID, want.PaymentID, want.ShopID, want.LocalReference, scope.Environment,
		scope.OrganizationID, scope.ProjectID, scope.PaymentMethod, want.AmountCents, want.Currency,
		want.OriginalPayinRef, want.PayinSource, want.DestNumber, ownerID).Scan(&want.PreparedAt)
	if err != nil {
		// PostgreSQL details can include the beneficiary. Preserve the
		// distinction between a business conflict and infrastructure failure
		// without returning the raw row or provider data.
		var pgErr *pq.Error
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23505":
				return nil, repository.ErrRefundPayoutIdentityConflict
			case "23514", "23503":
				return nil, repository.ErrRefundPayoutIdentityReview
			default:
				return nil, fmt.Errorf("insert refund payout identity: postgres code %s", pgErr.Code)
			}
		}
		return nil, fmt.Errorf("insert refund payout identity: %w", err)
	}
	return want, nil
}

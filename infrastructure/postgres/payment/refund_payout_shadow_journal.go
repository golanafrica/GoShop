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

func (r *PaymentRepositoryPostgres) LoadRefundShadowJournalExpectation(ctx context.Context, paymentID, refundID, claimID uuid.UUID, kind string) (*entity.RefundShadowJournalExpectation, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || claimID == uuid.Nil || (kind != entity.RefundShadowDebit && kind != entity.RefundShadowRecredit) {
		return nil, repository.ErrRefundShadowJournalReview
	}
	var exists bool
	err = r.queryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM refund_payout_shadow_batches
		WHERE refund_id=$1 AND payment_id=$2 AND shop_id=$3 AND claim_id=$4 AND kind=$5)
	`, refundID, paymentID, shopID, claimID, kind).Scan(&exists)
	if err != nil {
		return nil, refundShadowJournalError(err)
	}
	if exists {
		return nil, repository.ErrRefundShadowJournalExists
	}
	var x entity.RefundShadowJournalExpectation
	err = r.queryRowContext(ctx, `
		SELECT refund_id,payment_id,shop_id,claim_id,observation_id,kind,
		       environment,organization_id,project_id,payment_method,provider_payout_id,local_reference,currency,
		       principal_cents,escrow_contribution_cents,merchant_principal_cents,original_fees_cents,retained_commission_cents,
		       outgoing_fee_cents,approved_fee_cap_cents,guaranteed_fee_ceiling_cents,treasury_amount_cents,
		       escrow_already_released,submission_started_at,earliest_movement_at,
		       COALESCE(reverses_batch_id,'00000000-0000-0000-0000-000000000000'::uuid),original_movement_ref
		FROM refund_payout_shadow_context
		WHERE refund_id=$1 AND payment_id=$2 AND shop_id=$3 AND claim_id=$4 AND kind=$5
	`, refundID,paymentID,shopID,claimID,kind).Scan(
		&x.RefundID,&x.PaymentID,&x.ShopID,&x.ClaimID,&x.ObservationID,&x.Kind,
		&x.Scope.Environment,&x.Scope.OrganizationID,&x.Scope.ProjectID,&x.Scope.PaymentMethod,&x.ProviderPayoutID,&x.LocalReference,&x.Currency,
		&x.PrincipalCents,&x.EscrowContributionCents,&x.MerchantPrincipalCents,&x.OriginalFeesCents,&x.RetainedCommissionCents,
		&x.OutgoingFeeCents,&x.ApprovedFeeCapCents,&x.GuaranteedFeeCeilingCents,&x.TreasuryAmountCents,
		&x.EscrowAlreadyReleased,&x.SubmissionStartedAt,&x.EarliestMovementAt,&x.ReversesBatchID,&x.OriginalMovementRef)
	if err != nil {
		return nil, refundShadowJournalError(err)
	}
	if !x.Valid() {
		return nil, repository.ErrRefundShadowJournalReview
	}
	return &x,nil
}

func (r *PaymentRepositoryPostgres) RecordRefundShadowJournalBatch(ctx context.Context, before entity.RefundShadowJournalExpectation, proof entity.RefundShadowTreasuryEvidence) (*entity.RefundShadowJournalBatch,error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund shadow journal requires a transaction")
	}
	shopID,err := r.getShopID(ctx)
	if err != nil {
		return nil,err
	}
	if before.ShopID.String() != shopID || !before.Matches(proof,time.Now().UTC()) {
		return nil,repository.ErrRefundShadowJournalReview
	}
	proof.MovementAt = proof.MovementAt.UTC().Truncate(time.Microsecond)
	proof.ObservedAt = proof.ObservedAt.UTC().Truncate(time.Microsecond)
	if err := r.lockRefundForDispatchClaim(ctx,before.PaymentID,before.RefundID,shopID); err != nil {
		return nil,errors.Join(repository.ErrRefundShadowJournalReview,err)
	}
	after,err := r.LoadRefundShadowJournalExpectation(ctx,before.PaymentID,before.RefundID,before.ClaimID,before.Kind)
	if err != nil {
		return nil,err
	}
	if after == nil || *after != before || !after.Matches(proof,time.Now().UTC()) {
		return nil,repository.ErrRefundShadowJournalReview
	}
	b := &entity.RefundShadowJournalBatch{
		ID:uuid.New(), RefundID:after.RefundID, PaymentID:after.PaymentID, ShopID:after.ShopID,
		Kind:after.Kind, ReversesBatchID:after.ReversesBatchID, SandboxOnly:true,
		PrincipalCents:after.PrincipalCents, EscrowContributionCents:after.EscrowContributionCents,
		MerchantPrincipalCents:after.MerchantPrincipalCents, OriginalFeesCents:after.OriginalFeesCents,
		RetainedCommissionCents:after.RetainedCommissionCents, OutgoingFeeCents:after.OutgoingFeeCents, TreasuryAmountCents:after.TreasuryAmountCents,
	}
	err = r.queryRowContext(ctx, `
		INSERT INTO refund_payout_shadow_batches
		  (batch_id,refund_id,payment_id,shop_id,claim_id,observation_id,kind,environment,organization_id,project_id,
		   provider_payout_id,local_reference,currency,provider_movement_ref,reverses_batch_id,original_movement_ref,
		   principal_cents,escrow_contribution_cents,merchant_principal_cents,original_fees_cents,retained_commission_cents,
		   outgoing_fee_cents,treasury_amount_cents,escrow_already_released,movement_at,observed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NULLIF($15::uuid,'00000000-0000-0000-0000-000000000000'::uuid),$16,
		        $17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
		RETURNING recorded_at
	`, b.ID,after.RefundID,after.PaymentID,after.ShopID,after.ClaimID,after.ObservationID,after.Kind,
		after.Scope.Environment,after.Scope.OrganizationID,after.Scope.ProjectID,
		after.ProviderPayoutID,after.LocalReference,after.Currency,proof.MovementRef,after.ReversesBatchID,after.OriginalMovementRef,
		after.PrincipalCents,after.EscrowContributionCents,after.MerchantPrincipalCents,after.OriginalFeesCents,after.RetainedCommissionCents,
		after.OutgoingFeeCents,after.TreasuryAmountCents,after.EscrowAlreadyReleased,proof.MovementAt,proof.ObservedAt).Scan(&b.RecordedAt)
	if err != nil {
		return nil,refundShadowJournalError(err)
	}
	return b,nil
}

func refundShadowJournalError(err error) error {
	if errors.Is(err,sql.ErrNoRows) {
		return repository.ErrRefundShadowJournalReview
	}
	var pgErr *pq.Error
	if errors.As(err,&pgErr) {
		switch pgErr.Code {
		case "23505":
			return repository.ErrRefundShadowMovementConflict
		case "23514","23503","55P03","40001","40P01":
			return repository.ErrRefundShadowJournalReview
		default:
			return fmt.Errorf("refund shadow journal: postgres code %s",pgErr.Code)
		}
	}
	return fmt.Errorf("refund shadow journal: %w",err)
}

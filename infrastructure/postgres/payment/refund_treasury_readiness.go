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

var _ repository.RefundTreasuryReadinessRepository = (*PaymentRepositoryPostgres)(nil)

func (r *PaymentRepositoryPostgres) LoadRefundSettlementReadiness(ctx context.Context,paymentID,refundID,claimID uuid.UUID) (*entity.RefundSettlementReadiness,error) {
	shopID,err:=r.getShopID(ctx)
	if err!=nil { return nil,err }
	if paymentID==uuid.Nil || refundID==uuid.Nil || claimID==uuid.Nil { return nil,repository.ErrRefundTreasuryReadinessReview }
	var x entity.RefundSettlementReadiness
	err=r.queryRowContext(ctx,`
		SELECT refund_id,payment_id,shop_id,claim_id,environment,organization_id,project_id,payment_method,
		       local_reference,provider_payout_id,currency,principal_cents,guaranteed_fee_ceiling_cents,
		       submission_started_at,evidence_cutoff,outcome_status,fee_anomaly,recredit_anomaly,full_recredit_observed,fact_count,
		       debit_batch_id,debit_movement_ref,debit_amount_cents,debit_movement_at,
		       recredit_batch_id,recredit_movement_ref,recredit_original_movement_ref,recredit_amount_cents,recredit_movement_at,
		       shadow_batch_count,rehearsal_count,shadow_net_debit_cents,journal_net_debit_cents,rehearsal_net_debit_cents,
		       movement_identity_matches,journal_matches,rehearsal_matches,consumption_matches,outcome_movements_complete,
		       funding_hold_active,current_funding_identity_matches,wallet_ledger_matches_at_recording,wallet_ledger_matches_now,
		       wallet_reserve_matches,platform_ledger_matches,commission_evidence_matches,debit_commission_status,
		       wallet_frozen,wallet_debt_cents,local_treasury_matches,statement_context_ready,
		       sandbox_only,manual_review_required,provider_treasury_verified,provider_finality_verified,
		       dispatch_allowed,settlement_allowed,retry_allowed,release_allowed,commission_credit_allowed
		FROM refund_settlement_readiness WHERE refund_id=$1 AND payment_id=$2 AND shop_id=$3 AND claim_id=$4
	`,refundID,paymentID,shopID,claimID).Scan(
		&x.RefundID,&x.PaymentID,&x.ShopID,&x.ClaimID,&x.Scope.Environment,&x.Scope.OrganizationID,&x.Scope.ProjectID,&x.Scope.PaymentMethod,
		&x.LocalReference,&x.ProviderPayoutID,&x.Currency,&x.PrincipalCents,&x.GuaranteedFeeCeilingCents,
		&x.SubmissionStartedAt,&x.EvidenceCutoff,&x.OutcomeStatus,&x.FeeAnomaly,&x.RecreditAnomaly,&x.FullRecreditObserved,&x.FactCount,
		&x.Debit.BatchID,&x.Debit.MovementRef,&x.Debit.AmountCents,&x.Debit.MovementAt,
		&x.Recredit.BatchID,&x.Recredit.MovementRef,&x.Recredit.OriginalMovementRef,&x.Recredit.AmountCents,&x.Recredit.MovementAt,
		&x.ShadowBatchCount,&x.RehearsalCount,&x.ShadowNetDebitCents,&x.JournalNetDebitCents,&x.RehearsalNetDebitCents,
		&x.MovementIdentityMatches,&x.JournalMatches,&x.RehearsalMatches,&x.ConsumptionMatches,&x.OutcomeMovementsComplete,
		&x.FundingHoldActive,&x.CurrentFundingIdentityMatches,&x.WalletLedgerMatchesAtRecording,&x.WalletLedgerMatchesNow,
		&x.WalletReserveMatches,&x.PlatformLedgerMatches,&x.CommissionEvidenceMatches,&x.DebitCommissionStatus,
		&x.WalletFrozen,&x.WalletDebtCents,&x.LocalTreasuryMatches,&x.StatementContextReady,
		&x.SandboxOnly,&x.ManualReviewRequired,&x.ProviderTreasuryVerified,&x.ProviderFinalityVerified,
		&x.DispatchAllowed,&x.SettlementAllowed,&x.RetryAllowed,&x.ReleaseAllowed,&x.CommissionCreditAllowed)
	if errors.Is(err,sql.ErrNoRows) { return nil,repository.ErrRefundTreasuryReadinessReview }
	if err!=nil { return nil,fmt.Errorf("load refund settlement readiness: %w",err) }
	if !x.Safe() { return nil,repository.ErrRefundTreasuryReadinessReview }
	return &x,nil
}

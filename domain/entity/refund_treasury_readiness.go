package entity

import (
	"time"

	"github.com/google/uuid"
)

// RefundTreasuryMovement stores only immutable local shadow evidence.
// A nil batch ID means absent evidence, never a zero-value money movement.
type RefundTreasuryMovement struct {
	BatchID uuid.UUID
	MovementRef, OriginalMovementRef string
	AmountCents int64
	MovementAt time.Time
}

// RefundSettlementReadiness is a point-in-time, tenant-scoped sandbox review.
// All permissions and real provider verifications must stay false.
type RefundSettlementReadiness struct {
	RefundID, PaymentID, ShopID, ClaimID uuid.UUID
	Scope RefundPayoutScope
	LocalReference, ProviderPayoutID string
	Currency Currency
	PrincipalCents, GuaranteedFeeCeilingCents int64
	SubmissionStartedAt, EvidenceCutoff time.Time
	OutcomeStatus string
	FeeAnomaly, RecreditAnomaly, FullRecreditObserved bool
	FactCount int64
	Debit, Recredit RefundTreasuryMovement
	ShadowBatchCount, RehearsalCount int64
	ShadowNetDebitCents, JournalNetDebitCents, RehearsalNetDebitCents int64
	MovementIdentityMatches, JournalMatches, RehearsalMatches, ConsumptionMatches, OutcomeMovementsComplete bool
	FundingHoldActive, CurrentFundingIdentityMatches, WalletLedgerMatchesAtRecording, WalletLedgerMatchesNow bool
	WalletReserveMatches, PlatformLedgerMatches, CommissionEvidenceMatches bool
	DebitCommissionStatus string
	WalletFrozen bool
	WalletDebtCents int64
	LocalTreasuryMatches, StatementContextReady bool
	SandboxOnly, ManualReviewRequired, ProviderTreasuryVerified, ProviderFinalityVerified bool
	DispatchAllowed, SettlementAllowed, RetryAllowed, ReleaseAllowed, CommissionCreditAllowed bool
}

func (x RefundSettlementReadiness) Safe() bool {
	return x.RefundID!=uuid.Nil && x.PaymentID!=uuid.Nil && x.ShopID!=uuid.Nil && x.ClaimID!=uuid.Nil &&
		x.Scope.Environment=="sandbox" && x.Scope.Validate()==nil && x.Currency==CurrencyXOF &&
		x.LocalReference==RefundPayoutLocalReference(x.RefundID) &&
		x.PrincipalCents>0 && x.PrincipalCents%100==0 && x.GuaranteedFeeCeilingCents>=0 && x.GuaranteedFeeCeilingCents%100==0 &&
		!x.SubmissionStartedAt.IsZero() && !x.EvidenceCutoff.Before(x.SubmissionStartedAt) &&
		x.SandboxOnly && x.ManualReviewRequired && !x.ProviderTreasuryVerified && !x.ProviderFinalityVerified &&
		!x.DispatchAllowed && !x.SettlementAllowed && !x.RetryAllowed && !x.ReleaseAllowed && !x.CommissionCreditAllowed
}

// Blockers are cumulative; a matching local journal is not authorization.
// Provider capabilities and production authorization are deliberately absent.
func (x RefundSettlementReadiness) Blockers() []string {
	out := []string{"production_disabled","provider_treasury_not_verified","provider_finality_not_verified"}
	if x.OutcomeStatus!=RefundPayoutOutcomeSuccess { out=append(out,"outcome_not_uncontested_success") }
	if x.FullRecreditObserved { out=append(out,"full_recredit_review_required") }
	if x.FeeAnomaly { out=append(out,"fee_anomaly") }
	if x.RecreditAnomaly { out=append(out,"recredit_anomaly") }
	if !x.OutcomeMovementsComplete { out=append(out,"outcome_movement_evidence_incomplete_or_conflicting") }
	if !x.MovementIdentityMatches { out=append(out,"movement_identity_unproven") }
	if !x.JournalMatches { out=append(out,"shadow_journal_not_matched") }
	if !x.RehearsalMatches { out=append(out,"rehearsal_not_matched") }
	if !x.ConsumptionMatches { out=append(out,"escrow_consumption_not_matched") }
	if !x.LocalTreasuryMatches { out=append(out,"local_treasury_not_matched") }
	if !x.FundingHoldActive || !x.CurrentFundingIdentityMatches { out=append(out,"protected_funding_not_matched") }
	if !x.WalletLedgerMatchesAtRecording || !x.WalletLedgerMatchesNow { out=append(out,"wallet_ledger_not_matched") }
	if !x.WalletReserveMatches { out=append(out,"wallet_reserve_not_matched") }
	if !x.PlatformLedgerMatches { out=append(out,"platform_ledger_not_matched") }
	if !x.CommissionEvidenceMatches { out=append(out,"commission_recognition_review_required") }
	if x.WalletFrozen { out=append(out,"wallet_frozen") }
	if x.WalletDebtCents!=0 { out=append(out,"wallet_debt_review_required") }
	return out
}

// The statement reader receives only correlation and time scope, not local
// expected references, amounts or derived balances to echo back.
type RefundTreasuryStatementQuery struct {
	Scope RefundPayoutScope
	ProviderPayoutID, LocalReference string
	Currency Currency
	SubmissionStartedAt, RequiredThrough time.Time
}

type RefundTreasuryStatementEntry struct {
	Kind, MovementRef, OriginalMovementRef string
	ProviderPayoutID, LocalReference string
	Currency Currency
	AmountCents int64
	MovementAt time.Time
}

// Hypothetical authenticated, payout-scoped complete statement capability.
// Not a documented YengaPay API. No real adapter exists. Complete means all
// associated movements through CoverageEnd, not the whole provider project,
// not an exclusive liquidity guarantee, and NOT irreversible finality.
type RefundTreasuryStatement struct {
	Scope RefundPayoutScope
	ProviderPayoutID, LocalReference, StatementRef string
	Currency Currency
	Complete bool
	CoverageStart, CoverageEnd, ObservedAt time.Time
	Entries []RefundTreasuryStatementEntry
}

type RefundTreasuryStatementReview struct {
	Local RefundSettlementReadiness
	Status, StatementRef string
	CoverageStart, CoverageEnd, ObservedAt time.Time
	ObservedAmountsAvailable, StatementMatches bool
	ObservedDebitCents, ObservedRecreditCents int64
	// A statement match is only sandbox agreement; these remain false.
	ProviderTreasuryVerified, ProviderFinalityVerified, SettlementAllowed, RetryAllowed, ReleaseAllowed bool
}

func (x RefundSettlementReadiness) StatementQuery() (RefundTreasuryStatementQuery, bool) {
	q:=RefundTreasuryStatementQuery{Scope:x.Scope,ProviderPayoutID:x.ProviderPayoutID,LocalReference:x.LocalReference,Currency:x.Currency,
		SubmissionStartedAt:x.SubmissionStartedAt,RequiredThrough:x.EvidenceCutoff}
	valid:=x.Safe() && x.StatementContextReady && x.LocalTreasuryMatches && x.MovementIdentityMatches &&
		x.JournalMatches && x.RehearsalMatches && x.ConsumptionMatches && x.OutcomeMovementsComplete &&
		!x.FeeAnomaly && !x.RecreditAnomaly && refundPayoutIDPattern.MatchString(q.ProviderPayoutID) &&
		x.FactCount>0 && x.Debit.BatchID!=uuid.Nil && refundTreasuryMovementRef.MatchString(x.Debit.MovementRef) &&
		x.Debit.OriginalMovementRef=="" && x.Debit.AmountCents>=x.PrincipalCents && x.Debit.AmountCents%100==0 &&
		x.Debit.AmountCents-x.PrincipalCents<=x.GuaranteedFeeCeilingCents &&
		!x.Debit.MovementAt.Before(x.SubmissionStartedAt) && !x.Debit.MovementAt.After(x.EvidenceCutoff)
	if !valid { return q,false }
	if x.Recredit.BatchID==uuid.Nil {
		return q,x.ShadowBatchCount==1 && x.RehearsalCount==1 && x.OutcomeStatus==RefundPayoutOutcomeSuccess &&
			!x.FullRecreditObserved && x.ShadowNetDebitCents==x.Debit.AmountCents &&
			x.ShadowNetDebitCents==x.JournalNetDebitCents && x.ShadowNetDebitCents==x.RehearsalNetDebitCents
	}
	return q,x.ShadowBatchCount==2 && x.RehearsalCount==2 && x.OutcomeStatus==RefundPayoutOutcomeConflict &&
		x.FullRecreditObserved && refundTreasuryMovementRef.MatchString(x.Recredit.MovementRef) &&
		x.Recredit.MovementRef!=x.Debit.MovementRef && x.Recredit.OriginalMovementRef==x.Debit.MovementRef &&
		x.Recredit.AmountCents==x.Debit.AmountCents && !x.Recredit.MovementAt.Before(x.Debit.MovementAt) &&
		!x.Recredit.MovementAt.After(x.EvidenceCutoff) && x.ShadowNetDebitCents==0 &&
		x.JournalNetDebitCents==0 && x.RehearsalNetDebitCents==0
}

// Compare a read-only statement independently obtained for the exact payout.
// No arbitrary netting, tolerance, partial coverage or last-status-wins.
func (x RefundSettlementReadiness) CompareStatement(p *RefundTreasuryStatement, started, now time.Time) RefundTreasuryStatementReview {
	out:=RefundTreasuryStatementReview{Local:x,Status:"local_evidence_incomplete_review_required"}
	q,ok:=x.StatementQuery()
	if !ok { return out }
	out.Status="statement_unavailable_review_required"
	if p==nil { return out }
	out.Status="statement_scope_mismatch_review_required"
	if p.Scope!=q.Scope || p.ProviderPayoutID!=q.ProviderPayoutID || p.LocalReference!=q.LocalReference || p.Currency!=q.Currency ||
		!refundTreasuryMovementRef.MatchString(p.StatementRef) { return out }
	out.Status="statement_incomplete_or_stale_review_required"
	if !p.Complete || started.IsZero() || now.Before(started) || p.CoverageStart.IsZero() ||
		p.CoverageStart.After(q.SubmissionStartedAt) || p.CoverageEnd.Before(q.RequiredThrough) ||
		p.CoverageEnd.Before(started.Add(-5*time.Second)) || p.CoverageEnd.Before(p.CoverageStart) ||
		p.CoverageEnd.After(p.ObservedAt) || p.ObservedAt.Before(started.Add(-5*time.Second)) ||
		p.ObservedAt.Before(now.Add(-2*time.Minute)) || p.ObservedAt.After(now) { return out }
	out.StatementRef=p.StatementRef
	out.CoverageStart,out.CoverageEnd,out.ObservedAt=p.CoverageStart,p.CoverageEnd,p.ObservedAt
	out.Status="statement_movement_count_review_required"
	if int64(len(p.Entries))!=x.ShadowBatchCount { return out }
	var seenDebit,seenRecredit bool
	var mismatch bool
	for _,entry:=range p.Entries {
		out.Status="statement_movement_identity_review_required"
		if entry.ProviderPayoutID!=q.ProviderPayoutID || entry.LocalReference!=q.LocalReference || entry.Currency!=q.Currency ||
			!refundTreasuryMovementRef.MatchString(entry.MovementRef) || entry.AmountCents<=0 || entry.AmountCents%100!=0 ||
			entry.MovementAt.Before(q.SubmissionStartedAt) || entry.MovementAt.Before(p.CoverageStart) || entry.MovementAt.After(p.CoverageEnd) { return out }
		var expected RefundTreasuryMovement
		switch entry.Kind {
		case RefundShadowDebit:
			if seenDebit { return out }; seenDebit=true; expected=x.Debit; out.ObservedDebitCents=entry.AmountCents
		case RefundShadowRecredit:
			if seenRecredit || x.Recredit.BatchID==uuid.Nil { return out }; seenRecredit=true; expected=x.Recredit; out.ObservedRecreditCents=entry.AmountCents
		default:
			return out
		}
		if entry.MovementRef!=expected.MovementRef || entry.OriginalMovementRef!=expected.OriginalMovementRef ||
			!entry.MovementAt.UTC().Truncate(time.Microsecond).Equal(expected.MovementAt) { return out }
		if entry.AmountCents!=expected.AmountCents { mismatch=true }
	}
	if !seenDebit || seenRecredit!=(x.Recredit.BatchID!=uuid.Nil) { return out }
	out.ObservedAmountsAvailable=true
	if mismatch {
		out.Status="statement_amount_mismatch_review_required"
		return out
	}
	out.Status="sandbox_statement_matched_review_required"
	out.StatementMatches=true
	return out
}

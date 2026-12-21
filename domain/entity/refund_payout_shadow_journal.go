package entity

import (
	"math"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const (
	RefundShadowDebit = "debit"
	RefundShadowRecredit = "recredit"
)

var refundTreasuryMovementRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,254}$`)

// Immutable local context for sandbox accounting only. No production
// settlement, provider request or merchant permission is implied.
type RefundShadowJournalExpectation struct {
	RefundID, PaymentID, ShopID, ClaimID, ObservationID uuid.UUID
	Kind string
	Scope RefundPayoutScope
	ProviderPayoutID, LocalReference string
	Currency Currency
	PrincipalCents, EscrowContributionCents, MerchantPrincipalCents int64
	OriginalFeesCents, RetainedCommissionCents int64
	OutgoingFeeCents, ApprovedFeeCapCents, GuaranteedFeeCeilingCents, TreasuryAmountCents int64
	EscrowAlreadyReleased bool
	SubmissionStartedAt, EarliestMovementAt time.Time
	ReversesBatchID uuid.UUID
	OriginalMovementRef string
}

func (x RefundShadowJournalExpectation) Valid() bool {
	if x.RefundID == uuid.Nil || x.PaymentID == uuid.Nil || x.ShopID == uuid.Nil || x.ClaimID == uuid.Nil || x.ObservationID == uuid.Nil ||
		x.Scope.Environment != "sandbox" || x.Scope.Validate() != nil || x.Currency != CurrencyXOF ||
		!refundPayoutIDPattern.MatchString(x.ProviderPayoutID) || x.LocalReference != RefundPayoutLocalReference(x.RefundID) ||
		x.PrincipalCents <= 0 || x.PrincipalCents%100 != 0 || x.EscrowContributionCents < 0 ||
		x.EscrowContributionCents > x.PrincipalCents || x.MerchantPrincipalCents != x.PrincipalCents-x.EscrowContributionCents ||
		x.OriginalFeesCents < 0 || x.OriginalFeesCents > x.PrincipalCents || x.RetainedCommissionCents < 0 ||
		x.RetainedCommissionCents > x.PrincipalCents-x.OriginalFeesCents ||
		x.OutgoingFeeCents < 0 || x.OutgoingFeeCents%100 != 0 || x.ApprovedFeeCapCents < 0 || x.ApprovedFeeCapCents%100 != 0 ||
		x.GuaranteedFeeCeilingCents < x.OutgoingFeeCents || x.GuaranteedFeeCeilingCents > x.ApprovedFeeCapCents ||
		x.GuaranteedFeeCeilingCents%100 != 0 || x.PrincipalCents > math.MaxInt64-x.ApprovedFeeCapCents ||
		x.TreasuryAmountCents != x.PrincipalCents+x.OutgoingFeeCents || x.SubmissionStartedAt.IsZero() ||
		x.EarliestMovementAt.Before(x.SubmissionStartedAt) {
		return false
	}
	if x.EscrowAlreadyReleased {
		if x.EscrowContributionCents != 0 || x.MerchantPrincipalCents != x.PrincipalCents {
			return false
		}
	} else if x.EscrowContributionCents != x.PrincipalCents-x.OriginalFeesCents-x.RetainedCommissionCents {
		return false
	}
	switch x.Kind {
	case RefundShadowDebit:
		return x.ReversesBatchID == uuid.Nil && x.OriginalMovementRef == "" && x.EarliestMovementAt.Equal(x.SubmissionStartedAt)
	case RefundShadowRecredit:
		return x.ReversesBatchID != uuid.Nil && refundTreasuryMovementRef.MatchString(x.OriginalMovementRef)
	default:
		return false
	}
}

// Hypothetical independent, authenticated treasury movement observation.
// This is NOT a documented YengaPay response schema. No real reader exists.
// A status/webhook or balance snapshot alone cannot supply this proof.
type RefundShadowTreasuryEvidence struct {
	Scope RefundPayoutScope
	ProviderPayoutID, LocalReference, Kind, MovementRef, OriginalMovementRef string
	Currency Currency
	AmountCents int64
	MovementAt, ObservedAt time.Time
}

func (x RefundShadowJournalExpectation) Matches(p RefundShadowTreasuryEvidence, now time.Time) bool {
	return x.Valid() && p.Scope == x.Scope && p.ProviderPayoutID == x.ProviderPayoutID &&
		p.LocalReference == x.LocalReference && p.Kind == x.Kind && p.Currency == x.Currency &&
		p.AmountCents == x.TreasuryAmountCents && refundTreasuryMovementRef.MatchString(p.MovementRef) &&
		p.OriginalMovementRef == x.OriginalMovementRef && p.MovementRef != p.OriginalMovementRef &&
		!p.MovementAt.Before(x.EarliestMovementAt) && !p.MovementAt.After(p.ObservedAt) &&
		!p.ObservedAt.Before(now.Add(-2*time.Minute)) && !p.ObservedAt.After(now)
}

// A successful recording is a simulation batch, never a business settlement.
type RefundShadowJournalBatch struct {
	ID, RefundID, PaymentID, ShopID, ReversesBatchID uuid.UUID
	Kind string
	PrincipalCents, EscrowContributionCents, MerchantPrincipalCents int64
	OriginalFeesCents, RetainedCommissionCents, OutgoingFeeCents, TreasuryAmountCents int64
	SandboxOnly, SettlementAllowed, RetryAllowed bool
	RecordedAt time.Time
}

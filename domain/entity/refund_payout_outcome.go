package entity

import (
	"math"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const (
	RefundPayoutOutcomeAwaiting = "awaiting_verified_outcome"
	RefundPayoutOutcomeSuccess = "success_observed"
	RefundPayoutOutcomeFailure = "failure_observed"
	RefundPayoutOutcomeConflict = "conflicting_terminal_outcomes"
)

var refundPayoutIDPattern = regexp.MustCompile(`^YPPO[A-Za-z0-9._-]{1,200}$`)

// Internal immutable correlation for a possibly submitted payout. Unlike
// preflight it survives expiry, a wallet freeze, or a change of shop owner.
type RefundPayoutOutcomeExpectation struct {
	RefundID uuid.UUID
	PaymentID uuid.UUID
	ShopID uuid.UUID
	ClaimID uuid.UUID
	LocalReference string
	Scope RefundPayoutScope
	Currency Currency
	Destination string
	PrincipalCents int64
	GuaranteedFeeCeilingCents int64
	SubmissionStartedAt time.Time
	ProviderPayoutID string
}

// Evidence from a future trusted, authenticated and independently
// correlated provider read, not a webhook/public request or documented
// YengaPay wire schema. Recredit requires independent treasury evidence.
type RefundPayoutOutcomeObservation struct {
	Scope RefundPayoutScope
	LocalReference string
	ProviderPayoutID string
	Currency Currency
	Destination string
	PrincipalCents int64
	Status string
	OutgoingFeeCents int64
	RecreditedCents *int64
	ObservedAt time.Time
}

func (x RefundPayoutOutcomeExpectation) Valid() bool {
	_, err := RefundPayoutCandidate(x.Destination, x.Destination, "reconciliation")
	return x.RefundID != uuid.Nil && x.PaymentID != uuid.Nil && x.ShopID != uuid.Nil && x.ClaimID != uuid.Nil &&
		x.LocalReference == RefundPayoutLocalReference(x.RefundID) && x.Scope.Environment == "sandbox" &&
		x.Scope.Validate() == nil && x.Currency == CurrencyXOF && err == nil &&
		x.PrincipalCents > 0 && x.PrincipalCents%100 == 0 &&
		x.GuaranteedFeeCeilingCents >= 0 && x.GuaranteedFeeCeilingCents%100 == 0 &&
		x.PrincipalCents <= math.MaxInt64-x.GuaranteedFeeCeilingCents && !x.SubmissionStartedAt.IsZero() &&
		(x.ProviderPayoutID == "" || refundPayoutIDPattern.MatchString(x.ProviderPayoutID))
}

func (x RefundPayoutOutcomeExpectation) Matches(o RefundPayoutOutcomeObservation, now time.Time) bool {
	return x.Valid() && o.Scope == x.Scope && o.LocalReference == x.LocalReference &&
		refundPayoutIDPattern.MatchString(o.ProviderPayoutID) &&
		(x.ProviderPayoutID == "" || x.ProviderPayoutID == o.ProviderPayoutID) &&
		o.Currency == x.Currency && o.Destination == x.Destination && o.PrincipalCents == x.PrincipalCents &&
		(o.Status == "SUCCESS" || o.Status == "FAILED") &&
		o.OutgoingFeeCents >= 0 && o.OutgoingFeeCents%100 == 0 &&
		o.PrincipalCents <= math.MaxInt64-o.OutgoingFeeCents &&
		(o.RecreditedCents == nil || (*o.RecreditedCents >= 0 && *o.RecreditedCents%100 == 0)) &&
		!o.ObservedAt.Before(x.SubmissionStartedAt) && !o.ObservedAt.Before(now.Add(-2*time.Minute)) && !o.ObservedAt.After(now)
}

// Safe diagnostic, not a financial state transition. SettlementAllowed and
// RetryAllowed intentionally remain false, even for verified observations.
type RefundPayoutOutcomeReview struct {
	Status string `json:"status"`
	FeeAnomaly bool `json:"fee_anomaly"`
	RecreditAnomaly bool `json:"recredit_anomaly"`
	FullRecreditObserved bool `json:"full_recredit_observed"`
	FactCount int64 `json:"fact_count"`
	SettlementAllowed bool `json:"settlement_allowed"`
	RetryAllowed bool `json:"retry_allowed"`
}

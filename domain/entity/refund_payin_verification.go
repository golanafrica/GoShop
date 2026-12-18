package entity

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// RefundPayinExpectation is a read-only snapshot of a prepared, unsubmitted
// refund. The merchant-payment response must reconcile to the recorded gross
// customer charge and fees before it can be considered evidence.
type RefundPayinExpectation struct {
	Identity     RefundPayoutIdentity
	GrossCents   int64
	OriginalFeesCents int64
}

// RefundPayinEvidence proves only the observed original pay-in. It is not a
// payout fee quote, beneficiary KYC, or authority to send. RecordedAt is
// populated only by the database after durable capture.
type RefundPayinEvidence struct {
	RefundID       uuid.UUID
	PaymentID      uuid.UUID
	TransactionID  string
	PaymentIntentID string
	Environment    string
	OrganizationID string
	PayinProjectID string
	NetCents       int64
	FeesCents      int64
	GrossCents     int64
	ObservedAt     time.Time
	RecordedAt     time.Time
}

func (x RefundPayinExpectation) Validate() error {
	i := x.Identity
	if i.RefundID == uuid.Nil || i.PaymentID == uuid.Nil || i.ShopID == uuid.Nil ||
		i.LocalReference != RefundPayoutLocalReference(i.RefundID) ||
		i.ProviderPayoutID != nil || i.Currency != CurrencyXOF || i.Scope.Validate() != nil ||
		!ValidOriginalRefundPayinRef(i.OriginalPayinRef) ||
		x.GrossCents <= 0 || x.OriginalFeesCents < 0 || x.OriginalFeesCents >= x.GrossCents ||
		i.AmountCents <= 0 || i.AmountCents > x.GrossCents ||
		x.GrossCents%100 != 0 || x.OriginalFeesCents%100 != 0 || i.AmountCents%100 != 0 {
		return errors.New("invalid original pay-in expectation")
	}
	if _, err := RefundPayoutCandidate(i.DestNumber, i.DestNumber, i.PayinSource); err != nil {
		return errors.New("invalid original pay-in candidate")
	}
	return nil
}

// Only the PAYOUT methods shown in the official provider contract are eligible.
// No unsupported operator (e.g. CORIS, MTN, WAVE) is silently substituted.
func RefundPayinPayoutMethod(source string) (string, bool) {
	switch source {
	case "OrangeMoneyAPI", "ORANGE_MONEY":
		return "ORANGE_MONEY", true
	case "MoovMoneyAPI", "MOOV_MONEY":
		return "MOOV_MONEY", true
	case "SankMoneyAPI", "SANK_MONEY":
		return "SANK_MONEY", true
	case "TelecelMoneyAPI", "TELECEL_MONEY":
		return "TELECEL_MONEY", true
	default:
		return "", false
	}
}

// A captured observation must have the same strict identity and monetary
// semantics as the trusted reader, including freshness at write time.
var refundPayinObservedRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

func (x RefundPayinExpectation) ValidateObservation(got RefundPayinEvidence, now time.Time) error {
	i := x.Identity
	method, ok := RefundPayinPayoutMethod(i.PayinSource)
	if x.Validate() != nil || i.AmountCents != x.GrossCents || !ok || method != i.Scope.PaymentMethod ||
		got.PaymentID != i.PaymentID || got.RefundID != i.RefundID ||
		got.GrossCents != x.GrossCents || got.FeesCents != x.OriginalFeesCents ||
		got.NetCents != x.GrossCents-x.OriginalFeesCents ||
		got.Environment != i.Scope.Environment || got.OrganizationID != i.Scope.OrganizationID ||
		!refundPayoutScopeID.MatchString(got.PayinProjectID) || got.PayinProjectID == i.Scope.ProjectID ||
		!strings.HasPrefix(got.TransactionID, "YP") || !refundPayinObservedRef.MatchString(got.TransactionID) ||
		!refundPayinObservedRef.MatchString(got.PaymentIntentID) ||
		!ValidOriginalRefundPayinRef(got.TransactionID) || !ValidOriginalRefundPayinRef(got.PaymentIntentID) ||
		got.TransactionID == got.PaymentIntentID ||
		(got.TransactionID != i.OriginalPayinRef && got.PaymentIntentID != i.OriginalPayinRef) ||
		got.ObservedAt.IsZero() || got.ObservedAt.Before(now.Add(-2*time.Minute)) ||
		got.ObservedAt.After(now.Add(5*time.Second)) || !got.RecordedAt.IsZero() {
		return errors.New("invalid or stale original pay-in observation")
	}
	return nil
}

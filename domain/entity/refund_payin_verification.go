package entity

import (
	"errors"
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
// persisted claim, payout fee quote, beneficiary KYC, or authority to send.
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

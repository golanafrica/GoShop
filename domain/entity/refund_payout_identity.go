package entity

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var refundPayoutScopeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var refundPayoutMethod = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
var refundPayinSource = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var refundBFPhone = regexp.MustCompile(`^\+226[0-9]{8}$`)

// Scope is supplied only by internal code, never by a merchant HTTP body.
// Existing persisted 082-094 identities use the YengaPay evidence protocol;
// the method is not the PSP identifier. See RefundEvidenceRoute.
// PaymentMethod is a proposed PAYOUT method, not a verified provider mapping.
type RefundPayoutScope struct {
	Environment    string
	OrganizationID string
	ProjectID      string
	PaymentMethod  string
}

func (s RefundPayoutScope) Validate() error {
	if (s.Environment != "sandbox" && s.Environment != "production") ||
		!refundPayoutScopeID.MatchString(s.OrganizationID) ||
		!refundPayoutScopeID.MatchString(s.ProjectID) ||
		!refundPayoutMethod.MatchString(s.PaymentMethod) {
		return errors.New("invalid refund PAYOUT scope")
	}
	return nil
}

// RefundPayoutIdentity is an immutable local preparation record. It is NOT
// a dispatch claim, proof of beneficiary ownership or provider evidence.
type RefundPayoutIdentity struct {
	RefundID         uuid.UUID
	PaymentID        uuid.UUID
	ShopID           uuid.UUID
	LocalReference   string
	Scope            RefundPayoutScope
	AmountCents      int64
	Currency         Currency
	OriginalPayinRef string
	PayinSource      string
	DestNumber       string
	ProviderPayoutID *string
	PreparedBy       uuid.UUID
	PreparedAt       time.Time
}

func RefundPayoutLocalReference(refundID uuid.UUID) string {
	return "goshop-refund-" + refundID.String()
}

// RefundPayoutCandidate accepts only a persisted Burkina Faso pay-in number,
// matching the separately persisted customer phone. No fallback to the shop,
// order, caller input, placeholder, or an unverified arbitrary account.
// The result still requires independent PSP beneficiary verification.
func RefundPayoutCandidate(number, customerPhone, source string) (string, error) {
	if !refundPayinSource.MatchString(source) {
		return "", errors.New("missing or invalid original pay-in source")
	}
	switch {
	case len(number) == 8:
		number = "+226" + number
	case len(number) == 11 && strings.HasPrefix(number, "226"):
		number = "+" + number
	case len(number) == 13 && strings.HasPrefix(number, "00226"):
		number = "+" + number[2:]
	}
	if !refundBFPhone.MatchString(number) || number != customerPhone {
		return "", errors.New("original pay-in beneficiary requires review")
	}
	switch number[4:] {
	case "70000000", "70123456", "70707070", "78787878", "76658060":
		return "", errors.New("placeholder beneficiary requires review")
	}
	return number, nil
}

func ValidOriginalRefundPayinRef(ref string) bool {
	upper := strings.ToUpper(ref)
	return ref != "" && len(ref) <= 255 && strings.TrimSpace(ref) == ref &&
		!strings.HasPrefix(upper, "YPPO") && !strings.HasPrefix(upper, "YPCO")
}

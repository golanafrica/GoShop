package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
)

// Standalone operator-supplied expectations, not a DB reservation or proof of
// binding. Exactly one operation is permitted per invocation.
type SandboxRefundQualificationInput struct {
	Environment string                     `json:"environment"`
	Payin       *SandboxPayinQualification   `json:"payin,omitempty"`
	Payout      *SandboxPayoutQualification  `json:"payout,omitempty"`
}

type SandboxPayinQualification struct {
	OrganizationID   string    `json:"organization_id"`
	PayinProjectID   string    `json:"payin_project_id"`
	PayoutProjectID  string    `json:"payout_project_id"`
	ShopID           uuid.UUID `json:"shop_id"`
	PaymentID        uuid.UUID `json:"payment_id"`
	RefundID         uuid.UUID `json:"refund_id"`
	OriginalPayinRef string    `json:"original_payin_ref"`
	PayinSource      string    `json:"payin_source"`
	DestNumber       string    `json:"dest_number"`
	GrossCents       int64     `json:"gross_cents"`
	OriginalFeesCents *int64   `json:"original_fees_cents"`
}

type SandboxPayoutQualification struct {
	OrganizationID string `json:"organization_id"`
	ProjectID      string `json:"project_id"`
	PayoutID       string `json:"payout_id"`
	PaymentMethod  string `json:"payment_method"`
	DestNumber     string `json:"dest_number"`
	PrincipalCents int64  `json:"principal_cents"`
	FeeCapCents    *int64 `json:"fee_cap_cents"`
}

type SandboxQualificationCheck struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// No raw provider bodies, beneficiary, IDs, keys or project balance are
// output. Results are compatibility diagnostics only, NOT durable evidence.
type SandboxRefundQualificationReport struct {
	Environment string `json:"environment"`
	DiagnosticOnly bool `json:"diagnostic_only"`
	ObservedAt time.Time `json:"observed_at"`
	ObservedPayoutStatus YengaPayoutStatus `json:"observed_payout_status,omitempty"`
	Checks []SandboxQualificationCheck `json:"checks"`
	ProviderEvidenceAuthenticated bool `json:"provider_evidence_authenticated"`
	ProviderGuaranteesVerified bool `json:"provider_guarantees_verified"`
	ProviderFinalityVerified bool `json:"provider_finality_verified"`
	DispatchAllowed bool `json:"dispatch_allowed"`
	SettlementAllowed bool `json:"settlement_allowed"`
	RetryAllowed bool `json:"retry_allowed"`
	ReleaseAllowed bool `json:"release_allowed"`
}

const (
	qualificationMatched = "matched"
	qualificationReview = "review_required"
	qualificationUnavailable = "unavailable"
)

var errInvalidQualification = errors.New("invalid sandbox qualification input")

// Chosen by this tool, not by a caller-supplied URL. Input contains no secrets.
func DecodeSandboxRefundQualificationInput(r io.Reader) (SandboxRefundQualificationInput, error) {
	var in SandboxRefundQualificationInput
	const maxInput = 16 * 1024
	b, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil || len(b) > maxInput || checkRefundDiagnosticJSON(b) != nil {
		return in, errInvalidQualification
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || in.validate() != nil {
		return SandboxRefundQualificationInput{}, errInvalidQualification
	}
	return in, nil
}

func (p SandboxPayinQualification) expectation() entity.RefundPayinExpectation {
	x := entity.RefundPayinExpectation{
		Identity: entity.RefundPayoutIdentity{
			ShopID: p.ShopID, PaymentID: p.PaymentID, RefundID: p.RefundID,
			LocalReference: entity.RefundPayoutLocalReference(p.RefundID),
			Currency: entity.CurrencyXOF, AmountCents: p.GrossCents,
			OriginalPayinRef: p.OriginalPayinRef, PayinSource: p.PayinSource, DestNumber: p.DestNumber,
			Scope: entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: p.OrganizationID, ProjectID: p.PayoutProjectID},
		},
		GrossCents: p.GrossCents,
	}
	x.Identity.Scope.PaymentMethod, _ = entity.RefundPayinPayoutMethod(p.PayinSource)
	if p.OriginalFeesCents != nil {
		x.OriginalFeesCents = *p.OriginalFeesCents
	}
	return x
}

func (p SandboxPayoutQualification) expectation() YengaPayoutExpectation {
	return YengaPayoutExpectation{
		Environment: "sandbox", OrganizationID: p.OrganizationID, ProjectID: p.ProjectID, PayoutID: p.PayoutID,
		Currency: "XOF", AmountCents: p.PrincipalCents, PaymentMethod: p.PaymentMethod, DestNumber: p.DestNumber,
	}
}

func (in SandboxRefundQualificationInput) validate() error {
	if in.Environment != "sandbox" || (in.Payin == nil) == (in.Payout == nil) {
		return errInvalidQualification
	}
	if p := in.Payin; p != nil {
		if p.OriginalFeesCents == nil || !refundPayinScope.MatchString(p.PayinProjectID) ||
			p.PayinProjectID == p.PayoutProjectID || !refundPayinPathRef.MatchString(p.OriginalPayinRef) ||
			p.expectation().Validate() != nil {
			return errInvalidQualification
		}
		return nil
	}
	p := in.Payout
	method, supported := entity.RefundPayinPayoutMethod(p.PaymentMethod)
	_, phoneErr := entity.RefundPayoutCandidate(p.DestNumber, p.DestNumber, p.PaymentMethod)
	if !supported || method != p.PaymentMethod || phoneErr != nil ||
		!yengaPayoutScopeID.MatchString(p.OrganizationID) || !yengaPayoutScopeID.MatchString(p.ProjectID) ||
		!yengaPayoutID.MatchString(p.PayoutID) || p.PrincipalCents <= 0 || p.PrincipalCents%100 != 0 ||
		p.FeeCapCents == nil || *p.FeeCapCents < 0 || *p.FeeCapCents%100 != 0 ||
		p.PrincipalCents > math.MaxInt64-*p.FeeCapCents {
		return errInvalidQualification
	}
	return nil
}

func (r *SandboxRefundQualificationReport) add(name, result, reason string) {
	r.Checks = append(r.Checks, SandboxQualificationCheck{Name: name, Result: result, Reason: reason})
}

func (r *SandboxRefundQualificationReport) AllChecksMatched() bool {
	if r == nil || len(r.Checks) == 0 {
		return false
	}
	for _, c := range r.Checks {
		if c.Result != qualificationMatched {
			return false
		}
	}
	return true
}

// RunSandboxRefundQualification is explicitly opt-in from a standalone
// command. It has no DB, HTTP server, settlement or mutation dependency.
// The caller must supply a dedicated sandbox READ credential for the chosen
// operation. Nothing here infers the credential's actual scopes.
func RunSandboxRefundQualification(ctx context.Context, in SandboxRefundQualificationInput, key string) (*SandboxRefundQualificationReport, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if p := in.Payin; p != nil {
		reader, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
			APIKey: key, OrganizationID: p.OrganizationID, ProjectID: p.PayinProjectID, Environment: "sandbox",
		})
		if err != nil {
			return nil, errors.New("sandbox pay-in read configuration invalid")
		}
		return qualifySandboxPayin(ctx, reader, p), nil
	}
	p := in.Payout
	reader, err := NewYengaPayoutReader(YengaPayoutReaderConfig{
		APIKey: key, OrganizationID: p.OrganizationID, ProjectID: p.ProjectID, Environment: "sandbox",
	})
	if err != nil {
		return nil, errors.New("sandbox payout read configuration invalid")
	}
	return qualifySandboxPayout(ctx, reader, p), nil
}

func newSandboxQualificationReport() *SandboxRefundQualificationReport {
	return &SandboxRefundQualificationReport{
		Environment: "sandbox", DiagnosticOnly: true, ObservedAt: time.Now().UTC(),
	}
}

func qualifySandboxPayin(ctx context.Context, reader *YengaRefundPayinReader, p *SandboxPayinQualification) *SandboxRefundQualificationReport {
	r := newSandboxQualificationReport()
	x := p.expectation()
	o, err := reader.VerifyPayin(ctx, x)
	switch {
	case errors.Is(err, repository.ErrRefundPayinEvidenceUnavailable):
		r.add("payin_identity_and_gross", qualificationUnavailable, err.Error())
	case err != nil || o == nil || x.ValidateObservation(*o, time.Now().UTC()) != nil || o.PayinProjectID != p.PayinProjectID:
		r.add("payin_identity_and_gross", qualificationReview, "pay-in response does not match exact expected scope, payer, status, gross and fee")
	default:
		r.add("payin_identity_and_gross", qualificationMatched, "")
	}
	return r
}

func qualifySandboxPayout(ctx context.Context, reader *YengaPayoutReader, p *SandboxPayoutQualification) *SandboxRefundQualificationReport {
	r := newSandboxQualificationReport()
	x := p.expectation()
	o, err := reader.Verify(ctx, x)
	if err != nil {
		// The reader constructs its errors from safe constant reasons and
		// numeric HTTP status codes, never from response bodies or URLs.
		r.add("payout_identity_and_status", qualificationReview, err.Error())
		r.add("reported_cost", qualificationUnavailable, "identity/status did not match")
	} else {
		r.ObservedPayoutStatus = o.Status
		r.add("payout_identity_and_status", qualificationMatched, "")
		if _, err := refundReportedCostFromEvidence(o, x, *p.FeeCapCents); err != nil {
			r.add("reported_cost", qualificationReview, "requires SUCCESS, explicit zero operator fee, exact total and fee within cap")
		} else {
			r.add("reported_cost", qualificationMatched, "")
		}
	}
	scope := entity.RefundPayoutScope{
		Environment: "sandbox", OrganizationID: p.OrganizationID, ProjectID: p.ProjectID, PaymentMethod: p.PaymentMethod,
	}
	prefix := fmt.Sprintf("%s/groups/%s/project/%s/payout", reader.baseURL, p.OrganizationID, p.ProjectID)
	body, err := reader.readPayoutJSON(ctx, prefix+"/configs")
	if err != nil {
		r.add("operator_configuration", qualificationUnavailable, err.Error())
	} else if c, err := parseRefundPayoutConfigsForScope(body, scope, "", p.PrincipalCents, *p.FeeCapCents); err != nil {
		r.add("operator_configuration", qualificationReview, err.Error())
	} else if !c.OperatorActive || p.PrincipalCents < c.MinimumCents || p.PrincipalCents > c.MaximumCents {
		r.add("operator_configuration", qualificationReview, "operator inactive or principal outside limits")
	} else {
		r.add("operator_configuration", qualificationMatched, "")
	}
	body, err = reader.readPayoutJSON(ctx, prefix+"/stats")
	if err != nil {
		r.add("indicative_project_balance", qualificationUnavailable, err.Error())
	} else if balance, err := parseRefundPayoutBalance(body, scope); err != nil {
		r.add("indicative_project_balance", qualificationReview, err.Error())
	} else if balance < p.PrincipalCents+*p.FeeCapCents {
		r.add("indicative_project_balance", qualificationReview, "observed balance below principal plus approved cap")
	} else {
		r.add("indicative_project_balance", qualificationMatched, "balance observation only; no exclusive reservation")
	}
	return r
}

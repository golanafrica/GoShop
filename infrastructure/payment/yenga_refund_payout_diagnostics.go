package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
)

var _ repository.RefundPayoutIndicativeFundingReader = (*YengaPayoutReader)(nil)

// ReadRefundPayoutIndicativeFunding reads the documented configurations and
// statistics endpoints, NOT a guaranteed quote or a liquidity reservation.
// It is sandbox-only and never calls create, retry or any write endpoint.
func (r *YengaPayoutReader) ReadRefundPayoutIndicativeFunding(ctx context.Context, expected entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
	started := time.Now().UTC()
	scope := expected.Identity.Scope
	if !expected.Valid(started) || scope.Environment != "sandbox" || scope.Environment != r.config.Environment ||
		scope.OrganizationID != r.config.OrganizationID || scope.ProjectID != r.config.ProjectID {
		return nil, payoutEvidenceError("invalid local sandbox payout funding scope")
	}
	prefix := fmt.Sprintf("%s/groups/%s/project/%s/payout", r.baseURL, r.config.OrganizationID, r.config.ProjectID)
	configs, err := r.readPayoutJSON(ctx, prefix+"/configs")
	if err != nil {
		return nil, err
	}
	out, err := parseRefundPayoutConfigs(configs, expected)
	if err != nil {
		return nil, err
	}
	stats, err := r.readPayoutJSON(ctx, prefix+"/stats")
	if err != nil {
		return nil, err
	}
	balance, err := parseRefundPayoutBalance(stats, scope)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, payoutEvidenceError("refund payout funding read cancelled")
	}
	out.ProjectBalanceCents = balance
	// Use the earliest read time, never refresh stale tariff data with the
	// timestamp of the later balance read.
	out.ObservedAt = started
	if _, ok := expected.InspectIndicativeFunding(out, time.Now().UTC()); !ok {
		return nil, payoutEvidenceError("invalid or stale indicative funding observation")
	}
	return out, nil
}

// Reject duplicate keys (including case variants) at every level before
// decoding financial fields. Unknown extra fields are not interpreted.
func checkRefundDiagnosticJSON(body []byte) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return payoutEvidenceError("expected payout diagnostic JSON object")
	}
	var walk func(json.Token, int) error
	walk = func(token json.Token, depth int) error {
		if depth > 16 {
			return payoutEvidenceError("payout diagnostic JSON exceeds maximum depth")
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for d.More() {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok || seen[strings.ToLower(key)] {
					return payoutEvidenceError("ambiguous payout diagnostic field")
				}
				seen[strings.ToLower(key)] = true
				value, err := d.Token()
				if err != nil {
					return payoutEvidenceError("invalid payout diagnostic field")
				}
				if err := walk(value, depth+1); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return payoutEvidenceError("invalid payout diagnostic object")
			}
		case json.Delim('['):
			for d.More() {
				value, err := d.Token()
				if err != nil {
					return payoutEvidenceError("invalid payout diagnostic array")
				}
				if err := walk(value, depth+1); err != nil {
					return err
				}
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return payoutEvidenceError("invalid payout diagnostic array")
			}
		case json.Delim('}'), json.Delim(']'):
			return payoutEvidenceError("invalid payout diagnostic delimiter")
		}
		return nil
	}
	if err := walk(t, 0); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return payoutEvidenceError("unexpected trailing payout diagnostic data")
	}
	return nil
}

func optionalPayoutScopeMatches(raw json.RawMessage, expected string) bool {
	if len(raw) == 0 {
		return true // authenticated URL still supplies the scope
	}
	var v string
	return json.Unmarshal(raw, &v) == nil && v == expected
}

func parseRefundPayoutConfigs(body []byte, expected entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
	return parseRefundPayoutConfigsForScope(body, expected.Identity.Scope, expected.Identity.LocalReference, expected.Identity.AmountCents, expected.FeeCapCents)
}

// Shared parser for the operational preflight and standalone sandbox contract
// qualification. The latter does not manufacture a local funding snapshot.
func parseRefundPayoutConfigsForScope(body []byte, scope entity.RefundPayoutScope, localReference string, principal, feeCap int64) (*entity.RefundPayoutIndicativeFunding, error) {
	if err := checkRefundDiagnosticJSON(body); err != nil {
		return nil, err
	}
	type config struct {
		Method string `json:"method"`
		Active *bool `json:"isActive"`
		Fees struct {
			Percentage json.RawMessage `json:"percentage"`
		} `json:"fees"`
		Limits struct {
			Min json.RawMessage `json:"min"`
			Max json.RawMessage `json:"max"`
		} `json:"limits"`
	}
	var payload struct {
		ProjectID string `json:"projectId"`
		GroupID json.RawMessage `json:"groupId"`
		Currency json.RawMessage `json:"currency"`
		Configs []config `json:"configs"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, payoutEvidenceError("invalid payout configurations")
	}
	if payload.ProjectID != scope.ProjectID || !optionalPayoutScopeMatches(payload.GroupID, scope.OrganizationID) ||
		!optionalPayoutScopeMatches(payload.Currency, "XOF") {
		return nil, payoutEvidenceError("payout configurations scope mismatch")
	}
	var matched *config
	for i := range payload.Configs {
		method := payload.Configs[i].Method
		// The public config example explicitly uses ORANGE for ORANGE_MONEY.
		// Other aliases require proof; never guess by prefix or fuzzy matching.
		if method == scope.PaymentMethod || (method == "ORANGE" && scope.PaymentMethod == "ORANGE_MONEY") {
			if matched != nil {
				return nil, payoutEvidenceError("ambiguous payout operator configurations")
			}
			matched = &payload.Configs[i]
		}
	}
	if matched == nil || matched.Active == nil {
		return nil, payoutEvidenceError("payout operator configuration unavailable")
	}
	// One basis point = 0.01 percentage point; reuse exact decimal parser.
	// This is only the published rate, not the actual fee or fee ceiling.
	bps, err := yengaXOFToCents(matched.Fees.Percentage)
	if err != nil || bps > 10000 {
		return nil, payoutEvidenceError("payout published fee rate invalid")
	}
	minimum, err := yengaXOFToCents(matched.Limits.Min)
	if err != nil || minimum <= 0 || minimum%100 != 0 {
		return nil, payoutEvidenceError("payout minimum invalid")
	}
	maximum, err := yengaXOFToCents(matched.Limits.Max)
	if err != nil || maximum < minimum || maximum%100 != 0 {
		return nil, payoutEvidenceError("payout maximum invalid")
	}
	return &entity.RefundPayoutIndicativeFunding{
		Scope: scope, LocalReference: localReference,
		PrincipalCents: principal, ApprovedFeeCapCents: feeCap,
		OperatorActive: *matched.Active, PublishedFeeBasisPoints: bps,
		MinimumCents: minimum, MaximumCents: maximum,
	}, nil
}

func parseRefundPayoutBalance(body []byte, scope entity.RefundPayoutScope) (int64, error) {
	if err := checkRefundDiagnosticJSON(body); err != nil {
		return 0, err
	}
	var payload struct {
		ProjectID json.RawMessage `json:"projectId"`
		GroupID json.RawMessage `json:"groupId"`
		Currency json.RawMessage `json:"currency"`
		CurrentBalance json.RawMessage `json:"currentBalance"`
	}
	if err := json.Unmarshal(body, &payload); err != nil ||
		!optionalPayoutScopeMatches(payload.ProjectID, scope.ProjectID) ||
		!optionalPayoutScopeMatches(payload.GroupID, scope.OrganizationID) ||
		!optionalPayoutScopeMatches(payload.Currency, "XOF") {
		return 0, payoutEvidenceError("invalid payout statistics scope")
	}
	balance, err := yengaXOFToCents(payload.CurrentBalance)
	if err != nil {
		return 0, payoutEvidenceError("payout project balance unavailable")
	}
	return balance, nil
}

// YengaRefundReportedCost is a point-in-time, sandbox-only cost diagnostic.
// It is NOT independent treasury evidence or a terminal settlement permission.
type YengaRefundReportedCost struct {
	PrincipalCents, ReportedFeeCents, ReportedTotalDebitCents int64
	ObservedAt time.Time
	SettlementAllowed, RetryAllowed bool
}

// VerifyRefundReportedCost requires a known, independently bound payout ID,
// an exact whole-XOF principal, explicit zero operator-withdrawal-fee component,
// and reported total equal to principal plus fees within the approved cap.
// SUCCESS remains revisable; missing/positive operator fees need manual review.
// There is no caller, no local-reference binding by inference and no cash
// movement or finality proof.
func (r *YengaPayoutReader) VerifyRefundReportedCost(ctx context.Context, expected YengaPayoutExpectation, approvedFeeCapCents int64) (*YengaRefundReportedCost, error) {
	if expected.Environment != "sandbox" || r.config.Environment != "sandbox" ||
		expected.AmountCents <= 0 || expected.AmountCents%100 != 0 ||
		approvedFeeCapCents < 0 || approvedFeeCapCents%100 != 0 ||
		expected.AmountCents > math.MaxInt64-approvedFeeCapCents {
		return nil, payoutEvidenceError("invalid sandbox refund cost expectation")
	}
	o, err := r.Verify(ctx, expected)
	if err != nil {
		return nil, err
	}
	return refundReportedCostFromEvidence(o, expected, approvedFeeCapCents)
}

// Evaluate the very same GET observation rather than reading status and cost
// in separate requests that could straddle a late outcome correction.
func refundReportedCostFromEvidence(o *YengaPayoutEvidence, expected YengaPayoutExpectation, approvedFeeCapCents int64) (*YengaRefundReportedCost, error) {
	if o == nil || o.Status != YengaPayoutSuccess || o.OperatorWithdrawalFeesCents == nil ||
		*o.OperatorWithdrawalFeesCents != 0 || o.TotalDebitedCents == nil ||
		o.FeesCents < 0 || o.FeesCents%100 != 0 || o.FeesCents > approvedFeeCapCents ||
		*o.TotalDebitedCents != expected.AmountCents+o.FeesCents {
		return nil, payoutEvidenceError("refund reported cost requires manual review")
	}
	return &YengaRefundReportedCost{
		PrincipalCents: o.AmountCents, ReportedFeeCents: o.FeesCents,
		ReportedTotalDebitCents: *o.TotalDebitedCents, ObservedAt: o.ObservedAt,
	}, nil
}

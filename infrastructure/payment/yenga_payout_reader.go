package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrPayoutEvidenceUnavailable never authorizes a transfer retry or reversal.
var ErrPayoutEvidenceUnavailable = errors.New("YengaPay payout evidence unavailable")

type YengaPayoutStatus string

const (
	YengaPayoutPending YengaPayoutStatus = "PENDING"
	YengaPayoutSuccess YengaPayoutStatus = "SUCCESS"
	YengaPayoutFailed  YengaPayoutStatus = "FAILED"
)

// Separate credentials and scope from PayIn and merchant CashOut.
type YengaPayoutReaderConfig struct {
	OrganizationID string
	ProjectID      string
	APIKey         string
	Environment    string // production or sandbox; no implicit default
}

// Expectation must be constructed from immutable local outbound-transfer
// metadata, NOT the incoming webhook or the original PayIn reference.
type YengaPayoutExpectation struct {
	Environment    string
	OrganizationID string
	ProjectID      string
	PayoutID       string
	AmountCents    int64
	Currency       string
	PaymentMethod  string
	DestNumber     string
}

// Evidence is an observation, not permission to settle a refund. SUCCESS can
// subsequently become FAILED, and observation does not prove the net cash cost.
type YengaPayoutEvidence struct {
	Environment       string
	OrganizationID    string
	ProjectID         string
	PayoutID          string
	AmountCents       int64
	FeesCents         int64
	OperatorWithdrawalFeesCents *int64
	TotalDebitedCents *int64
	Currency          string
	PaymentMethod     string
	DestNumber        string
	Status            YengaPayoutStatus
	OperatorTransID   string
	ObservedAt        time.Time
}

// The reader cannot send funds, retry transfers or mutate a wallet.
type YengaPayoutReader struct {
	config     YengaPayoutReaderConfig
	baseURL    string
	httpClient *http.Client
}

var (
	yengaPayoutScopeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	yengaPayoutID      = regexp.MustCompile(`^YPPO[A-Za-z0-9._-]{1,200}$`)
)

func NewYengaPayoutReader(cfg YengaPayoutReaderConfig) (*YengaPayoutReader, error) {
	if !yengaPayoutScopeID.MatchString(cfg.OrganizationID) || !yengaPayoutScopeID.MatchString(cfg.ProjectID) {
		return nil, fmt.Errorf("invalid YengaPay PAYOUT organization or project ID")
	}
	if strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.APIKey) != cfg.APIKey {
		return nil, fmt.Errorf("YengaPay PAYOUT read API key is required")
	}
	var baseURL string
	switch cfg.Environment {
	case "production":
		baseURL = "https://api.yengapay.com/api/v1"
	case "sandbox":
		baseURL = "https://api.sandbox.yengapay.com/api/v1"
	default:
		return nil, fmt.Errorf("explicit YengaPay PAYOUT environment is required")
	}
	return &YengaPayoutReader{
		config:  cfg,
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
			// Never send the read credential to a redirect destination.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

const maxYengaPayoutResponseBytes = 64 * 1024

// Verify makes a read-only GET for a known PAYOUT operation. Not found,
// malformed response and network errors are all unknown outcomes.
func (r *YengaPayoutReader) Verify(ctx context.Context, expected YengaPayoutExpectation) (*YengaPayoutEvidence, error) {
	if expected.Environment != r.config.Environment || expected.OrganizationID != r.config.OrganizationID ||
		expected.ProjectID != r.config.ProjectID {
		return nil, payoutEvidenceError("local payout scope does not match reader configuration")
	}
	if !yengaPayoutID.MatchString(expected.PayoutID) {
		return nil, payoutEvidenceError("missing or invalid PAYOUT identifier")
	}
	if expected.AmountCents <= 0 || expected.Currency != "XOF" ||
		strings.TrimSpace(expected.PaymentMethod) == "" || strings.TrimSpace(expected.DestNumber) == "" {
		return nil, payoutEvidenceError("incomplete local payout identity")
	}

	// All path components have been constrained to safe identifier alphabets.
	endpoint := fmt.Sprintf("%s/groups/%s/project/%s/payout/%s",
		r.baseURL, expected.OrganizationID, expected.ProjectID, expected.PayoutID)
	body, err := r.readPayoutJSON(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	return validateYengaPayoutEvidence(body, expected)
}

// readPayoutJSON is used only with endpoints constructed from the validated
// reader scope. No provider response body, phone or credentials enter errors.
func (r *YengaPayoutReader) readPayoutJSON(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, payoutEvidenceError("cannot construct lookup request")
	}
	req.Header.Set("x-api-key", r.config.APIKey)
	req.Header.Set("Accept", "application/json")
	resp, err := r.httpClient.Do(req)
	if err != nil {
		// Provider credentials, response bodies and beneficiary data stay out of errors.
		return nil, payoutEvidenceError("lookup request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, payoutEvidenceError(fmt.Sprintf("lookup returned HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxYengaPayoutResponseBytes+1))
	if err != nil || len(body) > maxYengaPayoutResponseBytes {
		return nil, payoutEvidenceError("unreadable or oversized payout detail response")
	}
	return body, nil
}

func payoutEvidenceError(reason string) error {
	return fmt.Errorf("%w: %s", ErrPayoutEvidenceUnavailable, reason)
}

// Reject duplicate keys even with different capitalization, as encoding/json
// otherwise permits a later value to replace an earlier identity field.
func checkYengaPayoutObject(body []byte) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return payoutEvidenceError("expected payout detail object")
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return payoutEvidenceError("invalid payout detail key")
		}
		key, ok := token.(string)
		if !ok || seen[strings.ToLower(key)] {
			return payoutEvidenceError("ambiguous payout detail key")
		}
		seen[strings.ToLower(key)] = true
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil {
			return payoutEvidenceError("invalid payout detail value")
		}
	}
	last, err := dec.Token()
	if err != nil || last != json.Delim('}') {
		return payoutEvidenceError("invalid payout detail object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return payoutEvidenceError("unexpected trailing payout detail")
	}
	return nil
}

func validateYengaPayoutEvidence(body []byte, expected YengaPayoutExpectation) (*YengaPayoutEvidence, error) {
	if err := checkYengaPayoutObject(body); err != nil {
		return nil, err
	}
	var payload struct {
		ID              string            `json:"id"`
		GroupID         *string           `json:"groupId"`
		ProjectID       string            `json:"projectId"`
		Amount          json.RawMessage   `json:"amount"`
		Fees            json.RawMessage   `json:"fees"`
		TotalDebited    json.RawMessage   `json:"totalDebited"`
		OperatorWithdrawalFees json.RawMessage `json:"operatorWithdrawalFees"`
		Currency        string            `json:"currency"`
		PaymentMethod   string            `json:"paymentMethod"`
		DestNumber      string            `json:"destNumber"`
		Status          YengaPayoutStatus `json:"status"`
		OperatorTransID string            `json:"operatorTransId"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, payoutEvidenceError("invalid payout detail JSON")
	}
	if payload.ID != expected.PayoutID || payload.ProjectID != expected.ProjectID ||
		(payload.GroupID != nil && *payload.GroupID != expected.OrganizationID) {
		return nil, payoutEvidenceError("provider payout identity or project mismatch")
	}
	if payload.Currency != expected.Currency || payload.PaymentMethod != expected.PaymentMethod ||
		payload.DestNumber != expected.DestNumber {
		return nil, payoutEvidenceError("provider payout currency, method or destination mismatch")
	}
	amount, err := yengaXOFToCents(payload.Amount)
	if err != nil || amount != expected.AmountCents {
		return nil, payoutEvidenceError("missing, invalid or mismatched payout amount")
	}
	fees, err := yengaXOFToCents(payload.Fees)
	if err != nil {
		return nil, payoutEvidenceError("missing or invalid payout fees")
	}
	switch payload.Status {
	case YengaPayoutPending, YengaPayoutSuccess, YengaPayoutFailed:
	default:
		return nil, payoutEvidenceError("missing or unsupported payout status")
	}
	var operatorFees *int64
	if len(payload.OperatorWithdrawalFees) != 0 {
		value, err := yengaXOFToCents(payload.OperatorWithdrawalFees)
		if err != nil {
			return nil, payoutEvidenceError("invalid operator withdrawal fees")
		}
		operatorFees = &value
	}
	var total *int64
	if len(payload.TotalDebited) != 0 {
		value, err := yengaXOFToCents(payload.TotalDebited)
		// A failed payout may represent a provider-side recredit. Do not
		// infer a net debit from it or invent a total if absent.
		if err != nil || (payload.Status != YengaPayoutFailed && (value < amount || value-amount < fees)) {
			return nil, payoutEvidenceError("invalid payout total debit")
		}
		total = &value
	}
	return &YengaPayoutEvidence{
		Environment:       expected.Environment,
		OrganizationID:    expected.OrganizationID,
		ProjectID:         payload.ProjectID,
		PayoutID:          payload.ID,
		AmountCents:       amount,
		FeesCents:         fees,
		OperatorWithdrawalFeesCents: operatorFees,
		TotalDebitedCents: total,
		Currency:          payload.Currency,
		PaymentMethod:     payload.PaymentMethod,
		DestNumber:        payload.DestNumber,
		Status:            payload.Status,
		OperatorTransID:   payload.OperatorTransID,
		ObservedAt:        time.Now().UTC(),
	}, nil
}

// Conversion into GoShop's internal hundredths-of-XOF unit without float
// rounding. Reject missing, null, negative, exponent and sub-cent values.
func yengaXOFToCents(raw json.RawMessage) (int64, error) {
	const maxInt64 = int64(1<<63 - 1)
	parts := strings.Split(string(raw), ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, errors.New("invalid monetary amount")
	}
	for _, part := range parts {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, errors.New("invalid monetary amount")
			}
		}
	}
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || whole > maxInt64/100 {
		return 0, errors.New("monetary amount overflow")
	}
	var fraction int64
	if len(parts) == 2 {
		if len(parts[1]) == 0 || len(parts[1]) > 2 {
			return 0, errors.New("invalid monetary precision")
		}
		decimal := parts[1]
		if len(decimal) == 1 {
			decimal += "0"
		}
		fraction, err = strconv.ParseInt(decimal, 10, 64)
		if err != nil {
			return 0, errors.New("invalid monetary precision")
		}
	}
	if whole == maxInt64/100 && fraction > maxInt64%100 {
		return 0, errors.New("monetary amount overflow")
	}
	return whole*100 + fraction, nil
}

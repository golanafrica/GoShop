package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
)

const refundPayinMaxBody = 128 * 1024

var refundPayinPathRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)
var refundPayinScope = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Use a separate key with the documented "Lire les paiements" permission.
// The pay-in project is distinct from (and must not be inferred from) PAYOUT.
type YengaRefundPayinReadConfig struct {
	APIKey         string
	OrganizationID string
	ProjectID      string
	Environment    string // sandbox or production; mapped to test/prod on response
}

type YengaRefundPayinReader struct {
	cfg        YengaRefundPayinReadConfig
	baseURL    string
	httpClient *http.Client
}

func NewYengaRefundPayinReader(cfg YengaRefundPayinReadConfig) (*YengaRefundPayinReader, error) {
	if strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.APIKey) != cfg.APIKey || !refundPayinScope.MatchString(cfg.OrganizationID) ||
		!refundPayinScope.MatchString(cfg.ProjectID) ||
		(cfg.Environment != "sandbox" && cfg.Environment != "production") {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	baseURL := "https://api.yengapay.com/api/v1"
	if cfg.Environment == "sandbox" {
		baseURL = "https://api.sandbox.yengapay.com/api/v1"
	}
	return &YengaRefundPayinReader{
		cfg: cfg,
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
			// Never carry API credentials to a redirected destination.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// VerifyPayin makes exactly one read-only merchant-payment GET. Never use
// the existing permissive CheckStatus (intent, status and amount fallbacks)
// for a refund. No raw provider response or recipient is logged/returned.
func (r *YengaRefundPayinReader) VerifyPayin(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
	i := x.Identity
	if r == nil || x.Validate() != nil ||
		i.Scope.OrganizationID != r.cfg.OrganizationID ||
		i.Scope.Environment != r.cfg.Environment ||
		i.Scope.ProjectID == r.cfg.ProjectID ||
		!refundPayinPathRef.MatchString(i.OriginalPayinRef) {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	method, ok := entity.RefundPayinPayoutMethod(i.PayinSource)
	if !ok || method != i.Scope.PaymentMethod {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	endpoint := fmt.Sprintf("%s/groups/%s/merchant-payment/project/%s/payment/%s",
		r.baseURL, r.cfg.OrganizationID, r.cfg.ProjectID, i.OriginalPayinRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, repository.ErrRefundPayinEvidenceUnavailable
	}
	req.Header.Set("x-api-key", r.cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, repository.ErrRefundPayinEvidenceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Even a missing payment is not authority to refund or retry a payout.
		return nil, fmt.Errorf("%w: HTTP %d", repository.ErrRefundPayinEvidenceUnavailable, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, refundPayinMaxBody+1))
	if err != nil || len(b) > refundPayinMaxBody {
		return nil, repository.ErrRefundPayinEvidenceUnavailable
	}
	fields, err := decodeRefundPayinObject(b)
	if err != nil {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	return r.validateEvidence(fields, x)
}

// Reject duplicate top-level keys, aliases and missing required fields;
// arbitrary additional provider fields are ignored, never persisted.
func decodeRefundPayinObject(b []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("not a pay-in object")
	}
	out := make(map[string]json.RawMessage)
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		k, ok := tok.(string)
		if err != nil || !ok {
			return nil, errors.New("invalid pay-in field")
		}
		key := strings.ToLower(k)
		if seen[key] {
			return nil, errors.New("duplicate pay-in field")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, errors.New("invalid pay-in value")
		}
		out[k] = v
		seen[key] = true
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("invalid end of pay-in object")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("extra pay-in content")
	}
	return out, nil
}

func (r *YengaRefundPayinReader) validateEvidence(fields map[string]json.RawMessage, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
	i := x.Identity
	readString := func(k string) string {
		var s string
		if err := json.Unmarshal(fields[k], &s); err != nil {
			return ""
		}
		return s
	}
	readInt := func(k string) (int64, bool) {
		var n *int64
		if err := json.Unmarshal(fields[k], &n); err != nil || n == nil {
			return 0, false
		}
		return *n, true
	}
	apiEnv := "test"
	if r.cfg.Environment == "production" {
		apiEnv = "prod"
	}
	trans, intent := readString("transId"), readString("paymentIntentId")
	source := readString("paymentSource")
	if readString("apiEnv") != apiEnv || readString("projectId") != r.cfg.ProjectID ||
		readString("paymentStatus") != "DONE" || readString("currency") != "XOF" ||
		readString("reference") != i.PaymentID.String() ||
		!strings.HasPrefix(trans, "YP") || !refundPayinPathRef.MatchString(trans) || !entity.ValidOriginalRefundPayinRef(trans) ||
		!refundPayinPathRef.MatchString(intent) || !entity.ValidOriginalRefundPayinRef(intent) ||
		(i.OriginalPayinRef != trans && i.OriginalPayinRef != intent) || trans == intent ||
		source != i.PayinSource {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	// Ambiguous or conflicting alternative fields are not a reason to
	// accept a different status, transaction or amount.
	if v, ok := fields["transactionStatus"]; ok && (len(v) == 0 || readString("transactionStatus") != "DONE") {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	if v, ok := fields["status"]; ok && (len(v) == 0 || readString("status") != "DONE") {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	if _, ok := fields["transactionId"]; ok && readString("transactionId") != trans {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	payer, err := entity.RefundPayoutCandidate(readString("customerNumber"), i.DestNumber, source)
	if err != nil || payer != i.DestNumber {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	net, netOK := readInt("paymentAmount")
	fees, feesOK := readInt("paymentFees")
	if !netOK || !feesOK || net <= 0 || fees < 0 || net > math.MaxInt64/100 || fees > math.MaxInt64/100-net {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	if _, ok := fields["totalAmount"]; ok {
		total, valid := readInt("totalAmount")
		if !valid || total != net+fees {
			return nil, repository.ErrRefundPayinEvidenceReview
		}
	}
	if _, ok := fields["amount"]; ok {
		n, valid := readInt("amount")
		if !valid || n != net {
			return nil, repository.ErrRefundPayinEvidenceReview
		}
	}
	if _, ok := fields["fees"]; ok {
		n, valid := readInt("fees")
		if !valid || n != fees {
			return nil, repository.ErrRefundPayinEvidenceReview
		}
	}
	grossCents := (net+fees)*100
	if grossCents != x.GrossCents || fees*100 != x.OriginalFeesCents {
		// No silent adjustment to stored gross or fee values.
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	return &entity.RefundPayinEvidence{
		RefundID: i.RefundID, PaymentID: i.PaymentID, TransactionID: trans, PaymentIntentID: intent,
		Environment: r.cfg.Environment, OrganizationID: r.cfg.OrganizationID, PayinProjectID: r.cfg.ProjectID,
		NetCents: net*100, FeesCents: fees*100, GrossCents: grossCents, ObservedAt: time.Now().UTC(),
	}, nil
}

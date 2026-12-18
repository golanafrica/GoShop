package payment

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// Synthetic values only; never an actual customer or provider credential.
const payoutReaderFixture = `{
	"id":"YPPO20260730.0000.123.456",
	"projectId":"project_42",
	"groupId":"group_42",
	"amount":200,
	"fees":3,
	"totalDebited":203,
	"currency":"XOF",
	"paymentMethod":"ORANGE_MONEY",
	"destNumber":"+22670000000",
	"status":"SUCCESS",
	"operatorTransId":"synthetic-op-id"
}`

func readerExpectation() YengaPayoutExpectation {
	return YengaPayoutExpectation{
		Environment:    "sandbox",
		OrganizationID: "group_42",
		ProjectID:      "project_42",
		PayoutID:       "YPPO20260730.0000.123.456",
		AmountCents:    20000,
		Currency:       "XOF",
		PaymentMethod:  "ORANGE_MONEY",
		DestNumber:     "+22670000000",
	}
}

func newPayoutReaderForTest(t *testing.T) *YengaPayoutReader {
	t.Helper()
	r, err := NewYengaPayoutReader(YengaPayoutReaderConfig{
		OrganizationID: "group_42",
		ProjectID:      "project_42",
		APIKey:         "test-fixture-key",
		Environment:    "sandbox",
	})
	require.NoError(t, err)
	return r
}

func TestYengaPayoutReader_OnlyReadAndCorrelate(t *testing.T) {
	r := newPayoutReaderForTest(t)
	expected := readerExpectation()
	require.Equal(t, "https://api.sandbox.yengapay.com/api/v1", r.baseURL)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		if req.Method != http.MethodGet || req.URL.Path != "/api/v1/groups/group_42/project/project_42/payout/"+expected.PayoutID ||
			req.Header.Get("x-api-key") != "test-fixture-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payoutReaderFixture))
	}))
	defer server.Close()
	r.baseURL = server.URL + "/api/v1"
	got, err := r.Verify(context.Background(), expected)
	require.NoError(t, err)
	require.Equal(t, int32(1), requests.Load())
	require.Equal(t, expected.PayoutID, got.PayoutID)
	require.Equal(t, expected.ProjectID, got.ProjectID)
	require.Equal(t, expected.Environment, got.Environment)
	require.Equal(t, expected.AmountCents, got.AmountCents)
	require.Equal(t, int64(300), got.FeesCents)
	require.NotNil(t, got.TotalDebitedCents)
	require.Equal(t, int64(20300), *got.TotalDebitedCents)
	require.Equal(t, YengaPayoutSuccess, got.Status)
	require.False(t, got.ObservedAt.IsZero())
}

func TestYengaPayoutEvidence_RejectMismatchesAndMissingFields(t *testing.T) {
	tests := []struct {
		name string
		old  string
		new  string
	}{
		{"wrong payout", "YPPO20260730.0000.123.456", "YPPO-other"},
		{"wrong project", "project_42", "project_99"},
		{"wrong group", "group_42", "group_99"},
		{"wrong amount", `"amount":200`, `"amount":201`},
		{"missing amount", `"amount":200,`, ""},
		{"null amount", `"amount":200`, `"amount":null`},
		{"wrong currency", "XOF", "EUR"},
		{"wrong phone", "+22670000000", "+22671111111"},
		{"wrong operator", "ORANGE_MONEY", "MOOV_MONEY"},
		{"missing fees", `"fees":3,`, ""},
		{"negative fees", `"fees":3`, `"fees":-3`},
		{"invalid precision", `"fees":3`, `"fees":3.001`},
		{"inconsistent total", `"totalDebited":203`, `"totalDebited":200`},
		{"null total", `"totalDebited":203`, `"totalDebited":null`},
		{"unknown status", "SUCCESS", "DONE"},
		{"missing status", `"status":"SUCCESS",`, ""},
		{"missing project", `"projectId":"project_42",`, ""},
		{"missing currency", `"currency":"XOF",`, ""},
		{"missing beneficiary", `"destNumber":"+22670000000",`, ""},
		{"duplicate status", `"status":"SUCCESS"`, `"status":"FAILED","status":"SUCCESS"`},
		{"case duplicate amount", `"amount":200`, `"Amount":100,"amount":200`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(payoutReaderFixture, tc.old, tc.new, 1)
			require.NotEqual(t, payoutReaderFixture, body)
			got, err := validateYengaPayoutEvidence([]byte(body), readerExpectation())
			require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
			require.Nil(t, got)
		})
	}
}

func TestYengaPayoutEvidence_OutcomeObservation(t *testing.T) {
	for _, status := range []YengaPayoutStatus{YengaPayoutPending, YengaPayoutSuccess, YengaPayoutFailed} {
		t.Run(string(status), func(t *testing.T) {
			body := strings.Replace(payoutReaderFixture, "SUCCESS", string(status), 1)
			body = strings.Replace(body, `"totalDebited":203,`, "", 1)
			got, err := validateYengaPayoutEvidence([]byte(body), readerExpectation())
			require.NoError(t, err)
			require.Equal(t, status, got.Status)
			require.Nil(t, got.TotalDebitedCents, "absent total must not be invented")
		})
	}
	body := strings.Replace(payoutReaderFixture, "SUCCESS", "FAILED", 1)
	body = strings.Replace(body, `"totalDebited":203`, `"totalDebited":0`, 1)
	got, err := validateYengaPayoutEvidence([]byte(body), readerExpectation())
	require.NoError(t, err)
	require.Equal(t, YengaPayoutFailed, got.Status)
	require.Equal(t, int64(0), *got.TotalDebitedCents)
}

func TestYengaPayoutReader_InvalidLocalIdentityNeverSendsRequest(t *testing.T) {
	r := newPayoutReaderForTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("invalid local identity reached HTTP server")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	r.baseURL = server.URL
	for _, change := range []func(*YengaPayoutExpectation){
		func(e *YengaPayoutExpectation) { e.ProjectID = "other" },
		func(e *YengaPayoutExpectation) { e.OrganizationID = "other" },
		func(e *YengaPayoutExpectation) { e.Environment = "production" },
		func(e *YengaPayoutExpectation) { e.PayoutID = "YPCO123" },
		func(e *YengaPayoutExpectation) { e.PayoutID = "../YPPO123" },
		func(e *YengaPayoutExpectation) { e.PayoutID = "YPPO123?x=1" },
		func(e *YengaPayoutExpectation) { e.AmountCents = 0 },
		func(e *YengaPayoutExpectation) { e.Currency = "EUR" },
		func(e *YengaPayoutExpectation) { e.DestNumber = "" },
		func(e *YengaPayoutExpectation) { e.PaymentMethod = "" },
	} {
		expected := readerExpectation()
		change(&expected)
		got, err := r.Verify(context.Background(), expected)
		require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
		require.Nil(t, got)
	}
}

func TestYengaPayoutReader_UnavailableNeverMeansFailed(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusNotFound, `{"status":"FAILED"}`},
		{http.StatusUnauthorized, "secret-like-provider-output"},
		{http.StatusTooManyRequests, ""},
		{http.StatusInternalServerError, ""},
		{http.StatusOK, `{"status":"FAILED"}`},
		{http.StatusOK, "null"},
		{http.StatusOK, payoutReaderFixture + "{}"},
		{http.StatusOK, strings.Repeat("x", maxYengaPayoutResponseBytes+1)},
	} {
		r := newPayoutReaderForTest(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		got, err := func() (*YengaPayoutEvidence, error) {
			defer server.Close()
			r.baseURL = server.URL
			return r.Verify(context.Background(), readerExpectation())
		}()
		require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
		require.Nil(t, got)
		require.NotContains(t, err.Error(), "secret-like-provider-output")
	}
}

func TestYengaPayoutReader_DoesNotFollowRedirects(t *testing.T) {
	r := newPayoutReaderForTest(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("redirect destination was contacted")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	r.baseURL = redirect.URL
	got, err := r.Verify(context.Background(), readerExpectation())
	require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
	require.Nil(t, got)
}

func TestNewYengaPayoutReader_ExplicitEnvironmentAndScope(t *testing.T) {
	valid := YengaPayoutReaderConfig{
		OrganizationID: "group_42",
		ProjectID:      "project_42",
		APIKey:         "test-fixture-key",
		Environment:    "production",
	}
	r, err := NewYengaPayoutReader(valid)
	require.NoError(t, err)
	require.Equal(t, "https://api.yengapay.com/api/v1", r.baseURL)
	for _, change := range []func(*YengaPayoutReaderConfig){
		func(c *YengaPayoutReaderConfig) { c.Environment = "" },
		func(c *YengaPayoutReaderConfig) { c.ProjectID = "../../merchant" },
		func(c *YengaPayoutReaderConfig) { c.OrganizationID = "group/other" },
		func(c *YengaPayoutReaderConfig) { c.APIKey = "" },
	} {
		cfg := valid
		change(&cfg)
		got, err := NewYengaPayoutReader(cfg)
		require.Error(t, err)
		require.Nil(t, got)
	}
}

func TestYengaXOFToCents_ExactConversion(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		cents int64
	}{
		{"0", 0},
		{"200", 20000},
		{"3.5", 350},
		{"3.05", 305},
		{"92233720368547758.07", 1<<63 - 1},
	} {
		got, err := yengaXOFToCents([]byte(tc.raw))
		require.NoError(t, err)
		require.Equal(t, tc.cents, got)
	}
	for _, raw := range []string{"", "null", "-1", `"200"`, "9e2", "0.001", "92233720368547758.08", "9223372036854775808", "1."} {
		got, err := yengaXOFToCents([]byte(raw))
		require.Error(t, err)
		require.Zero(t, got)
	}
}

func TestYengaPayoutReader_CancelledContext(t *testing.T) {
	r := newPayoutReaderForTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Error("cancelled context reached HTTP server")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	r.baseURL = server.URL
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := r.Verify(ctx, readerExpectation())
	require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
	require.Nil(t, got)
}

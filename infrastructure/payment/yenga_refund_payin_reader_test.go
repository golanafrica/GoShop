package payment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func refundPayinTestExpectation() entity.RefundPayinExpectation {
	id := uuid.New()
	return entity.RefundPayinExpectation{
		Identity: entity.RefundPayoutIdentity{
			RefundID: id, PaymentID: uuid.New(), ShopID: uuid.New(),
			LocalReference: entity.RefundPayoutLocalReference(id),
			Scope: entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "test-org", ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY"},
			AmountCents: 50000, Currency: entity.CurrencyXOF, OriginalPayinRef: "intent-test-1",
			PayinSource: "OrangeMoneyAPI", DestNumber: "+22671234567",
		},
		GrossCents: 50000, OriginalFeesCents: 1000,
	}
}

func refundPayinTestFields(x entity.RefundPayinExpectation) map[string]any {
	return map[string]any{
		"apiEnv": "test", "projectId": "test-payin", "paymentStatus": "DONE",
		"transId": "YP-test-1", "paymentIntentId": x.Identity.OriginalPayinRef,
		"reference": x.Identity.PaymentID.String(), "paymentSource": x.Identity.PayinSource,
		"customerNumber": "71234567", "currency": "XOF", "paymentAmount": 490, "paymentFees": 10,
		"totalAmount": 500,
	}
}

func newRefundPayinTestReader(t *testing.T, handler http.HandlerFunc) *YengaRefundPayinReader {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	r, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
		APIKey: "test-read-only-key", OrganizationID: "test-org", ProjectID: "test-payin", Environment: "sandbox",
	})
	require.NoError(t, err)
	r.baseURL = s.URL
	return r
}

func TestYengaRefundPayinReader_VerifiesExactGrossFeeAndRecipient(t *testing.T) {
	x := refundPayinTestExpectation()
	r := newRefundPayinTestReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/groups/test-org/merchant-payment/project/test-payin/payment/intent-test-1" ||
			req.Header.Get("x-api-key") != "test-read-only-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(refundPayinTestFields(x))
	})
	got, err := r.VerifyPayin(context.Background(), x)
	require.NoError(t, err)
	require.Equal(t, x.Identity.PaymentID, got.PaymentID)
	require.Equal(t, "YP-test-1", got.TransactionID)
	require.Equal(t, int64(49000), got.NetCents)
	require.Equal(t, int64(1000), got.FeesCents)
	require.Equal(t, int64(50000), got.GrossCents)
	require.False(t, got.ObservedAt.IsZero())
}

func TestYengaRefundPayinReader_RejectsUnverifiedEvidence(t *testing.T) {
	for _, tc := range []struct { name, key string; value any; remove bool }{
		{"missing explicit fee", "paymentFees", nil, true},
		{"null fee", "paymentFees", nil, false},
		{"wrong gross", "paymentAmount", 491, false},
		{"wrong fee", "paymentFees", 11, false},
		{"negative fee", "paymentFees", -1, false},
		{"overflow", "paymentAmount", int64(9223372036854775807), false},
		{"fractional XOF", "paymentAmount", 490.5, false},
		{"numeric string", "paymentAmount", "490", false},
		{"wrong total", "totalAmount", 501, false},
		{"wrong tenant project", "projectId", "other", false},
		{"wrong reference", "reference", uuid.NewString(), false},
		{"wrong intent", "paymentIntentId", "other-intent", false},
		{"wrong status", "paymentStatus", "PENDING", false},
		{"conflicting status", "status", "FAILED", false},
		{"wrong currency", "currency", "XAF", false},
		{"wrong environment", "apiEnv", "prod", false},
		{"wrong phone", "customerNumber", "71234568", false},
		{"wrong operator", "paymentSource", "MoovMoneyAPI", false},
		{"payout id substituted", "transId", "YPPO-fake", false},
		{"cashout id substituted", "transId", "YPCO-fake", false},
		{"conflicting transaction", "transactionId", "YP-other", false},
	}{
		t.Run(tc.name, func(t *testing.T) {
			x := refundPayinTestExpectation()
			r := newRefundPayinTestReader(t, func(w http.ResponseWriter, req *http.Request) {
				fields := refundPayinTestFields(x)
				if tc.remove { delete(fields, tc.key) } else { fields[tc.key] = tc.value }
				_ = json.NewEncoder(w).Encode(fields)
			})
			got, err := r.VerifyPayin(context.Background(), x)
			require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
			require.Nil(t, got)
		})
	}
}

func TestYengaRefundPayinReader_BlocksInvalidScopeAndRedirect(t *testing.T) {
	x := refundPayinTestExpectation()
	var calls atomic.Int32
	r := newRefundPayinTestReader(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		http.Redirect(w, req, "/other", http.StatusFound)
	})
	bad := x
	bad.Identity.Scope.PaymentMethod = "MOOV_MONEY"
	_, err := r.VerifyPayin(context.Background(), bad)
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	bad = x
	bad.Identity.Scope.ProjectID = "test-payin"
	_, err = r.VerifyPayin(context.Background(), bad)
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	bad = x
	bad.Identity.OriginalPayinRef = "../payout"
	_, err = r.VerifyPayin(context.Background(), bad)
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	require.Zero(t, calls.Load())
	_, err = r.VerifyPayin(context.Background(), x)
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceUnavailable)
	require.Equal(t, int32(1), calls.Load()) // redirect was not followed
}

func TestYengaRefundPayinReader_RejectsDuplicateTrailingAndOversized(t *testing.T) {
	x := refundPayinTestExpectation()
	b, err := json.Marshal(refundPayinTestFields(x))
	require.NoError(t, err)
	for _, body := range []string{
		string(b[:len(b)-1])+`,"paymentFees":10}`,
		string(b[:len(b)-1])+`,"PAYMENTFEES":10}`,
		string(b)+"{}",
		strings.Repeat("x", refundPayinMaxBody+1),
	} {
		r := newRefundPayinTestReader(t, func(w http.ResponseWriter, req *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		got, err := r.VerifyPayin(context.Background(), x)
		require.Error(t, err)
		require.Nil(t, got)
	}
}

func TestYengaRefundPayinReader_EnvironmentHost(t *testing.T) {
	for env, want := range map[string]string{
		"sandbox": "https://api.sandbox.yengapay.com/api/v1",
		"production": "https://api.yengapay.com/api/v1",
	} {
		r, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
			APIKey: "synthetic-read-key", OrganizationID: "org", ProjectID: "payin", Environment: env,
		})
		require.NoError(t, err)
		require.Equal(t, want, r.baseURL)
	}
	for _, key := range []string{"", " ", " synthetic-read-key "} {
		_, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
			APIKey: key, OrganizationID: "org", ProjectID: "payin", Environment: "sandbox",
		})
		require.Error(t, err)
	}
}

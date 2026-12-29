package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func signYengaPayWebhookV622(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestYengaPayValidateWebhook_V622_ProjectIDGuard(t *testing.T) {
	const secret = "test-webhook-secret-v622"

	provider, err := NewYengaPayProvider(YengaPayConfig{
		APIKey:         "test-api-key",
		OrganizationID: "test-org-id",
		ProjectID:      "proj-prod-1",
		WebhookSecret:  secret,
	})
	if err != nil {
		t.Fatalf("NewYengaPayProvider failed: %v", err)
	}

	testCases := []struct {
		name      string
		payload   string
		expectErr bool
		errSubstr string
	}{
		{
			name:      "missing projectId rejected",
			payload:   `{"paymentStatus":"SUCCESS","transId":"tx-v622-1","paymentAmount":1000}`,
			expectErr: true,
			errSubstr: "webhook project_id mismatch",
		},
		{
			name:      "mismatched projectId rejected",
			payload:   `{"projectId":"proj-other-2","paymentStatus":"SUCCESS","transId":"tx-v622-2","paymentAmount":1000}`,
			expectErr: true,
			errSubstr: "webhook project_id mismatch",
		},
		{
			name:      "matching projectId accepted",
			payload:   `{"projectId":"proj-prod-1","paymentStatus":"SUCCESS","transId":"tx-v622-3","paymentAmount":1000}`,
			expectErr: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.payload)
			sig := signYengaPayWebhookV622(secret, raw)

			ev, err := provider.ValidateWebhook(context.Background(), raw, sig)
			if tc.expectErr {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tc.errSubstr)
				}
				if !strings.Contains(err.Error(), tc.errSubstr) {
					t.Fatalf("expected error containing %q, got %q", tc.errSubstr, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if ev == nil {
				t.Fatalf("expected non-nil webhook event")
			}
		})
	}
}

func TestYengaPayCheckStatus_V622_DoesNotLeakResponseBody(t *testing.T) {
	const leakedSecret = "SECRET_MSISDN_999"

	for _, statusCode := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run("HTTP_"+strconv.Itoa(statusCode), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(statusCode)
				_, _ = w.Write([]byte(`{"error":"upstream failure","msisdn":"` + leakedSecret + `"}`))
			}))
			defer server.Close()

			provider, err := NewYengaPayProvider(YengaPayConfig{
				APIKey:         "test-api-key",
				OrganizationID: "test-org-id",
				ProjectID:      "proj-prod-1",
				BaseURL:        server.URL,
			})
			if err != nil {
				t.Fatalf("NewYengaPayProvider failed: %v", err)
			}

			_, err = provider.CheckStatus(context.Background(), "ref-v622")
			if err == nil {
				t.Fatalf("expected error for HTTP %d, got nil", statusCode)
			}
			if strings.Contains(err.Error(), leakedSecret) {
				t.Fatalf("error leaked response body secret %q: %q", leakedSecret, err.Error())
			}
			if !strings.Contains(err.Error(), strconv.Itoa(statusCode)) {
				t.Fatalf("expected error to mention HTTP status %d, got %q", statusCode, err.Error())
			}
		})
	}
}

package wallet_handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/tenant"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// A merchant-controlled amount or resolution must never cause a ledger write.
// A nil dependency makes any accidental usecase invocation fail this test.
func TestLegacyWalletMutationsFailClosed(t *testing.T) {
	router := chi.NewRouter()
	NewWalletHandler(nil).RegisterRoutes(router)

	tests := []struct {
		name string
		path string
		body string
		code string
	}{
		{"deposit", "/deposit", `{"amount_cents":1000000}`, "WALLET_DEPOSIT_REQUIRES_VERIFICATION"},
		{"withdraw", "/withdraw", `{"amount_cents":25000}`, "WALLET_WITHDRAWAL_LEGACY_DISABLED"},
		{"unfreeze_paid", "/unfreeze", `{"resolution":"paid","deposit_amount_cents":1000000}`, "WALLET_UNFREEZE_REQUIRES_REVIEW"},
		{"unfreeze_waived", "/unfreeze", `{"resolution":"waived"}`, "WALLET_UNFREEZE_REQUIRES_REVIEW"},
		{"unfreeze_escalated", "/unfreeze", `{"resolution":"escalated"}`, "WALLET_UNFREEZE_REQUIRES_REVIEW"},
		{"malformed_deposit", "/deposit", "{", "WALLET_DEPOSIT_REQUIRES_VERIFICATION"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req = req.WithContext(tenant.WithTenant(req.Context(), &entity.Shop{ID: uuid.New()}))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
			}
			var response struct {
				Code    string `json:"code"`
				Status  int    `json:"status"`
				Success bool   `json:"success"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Code != tc.code || response.Status != http.StatusForbidden || response.Success {
				t.Fatalf("unexpected response: %+v", response)
			}
		})
	}
}

func TestLegacyWalletMutationsRequireTenant(t *testing.T) {
	router := chi.NewRouter()
	NewWalletHandler(nil).RegisterRoutes(router)

	for _, path := range []string{"/deposit", "/withdraw", "/unfreeze"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

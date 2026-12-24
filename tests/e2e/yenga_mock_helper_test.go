package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// setupMockYengaPay configure un serveur HTTP mock pour intercepter les appels Yenga Pay en E2E
func setupMockYengaPay(t *testing.T) {
	t.Helper()

	var seq atomic.Int64
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := seq.Add(1)
		id := fmt.Sprintf("YP-E2E-%d-%d", time.Now().UnixNano(), n)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":                              id,
			"checkoutPageUrlWithPaymentToken": "http://127.0.0.1/mock-checkout/" + id,
		})
	}))
	t.Cleanup(mockServer.Close)

	t.Setenv("YENGA_PAY_API_KEY", "test-api-key-e2e")
	t.Setenv("YENGA_PAY_ORGANIZATION_ID", "test-org-e2e")
	t.Setenv("YENGA_PAY_PROJECT_ID", "test-project-e2e")
	t.Setenv("YENGA_PAY_ENV", "sandbox")
	t.Setenv("YENGA_PAY_BASE_URL", mockServer.URL) // 🆕 Redirection vers le mock local
}
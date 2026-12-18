package middl

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"
)

func idemTestRequest() *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/withdrawals", strings.NewReader(`{"amount_cents":500}`))
	req.Header.Set(IdempotencyKeyHeader, "test-key")
	req.Header.Set("Content-Type", "application/json")
	return req.WithContext(utils.WithUserID(tenant.WithTenant(req.Context(), &entity.Shop{ID: uuid.New()}), uuid.NewString()))
}

func TestIdempotencyStorageFailureNeverExecutes(t *testing.T) {
	repo := mockrepo.NewMockIdempotencyRepository(gomock.NewController(t))
	repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("database unavailable"))
	handler := IdempotencyMiddleware(IdempotencyConfig{IdempotencyRepo: repo})(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("handler executed without reservation")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, idemTestRequest())
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestIdempotencyRetainsUncertainReservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		save   bool
		want   int
	}{
		{"handler_5xx", http.StatusInternalServerError, false, http.StatusInternalServerError},
		{"save_failed", http.StatusCreated, true, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := mockrepo.NewMockIdempotencyRepository(gomock.NewController(t))
			repo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			if tc.save {
				repo.EXPECT().UpdateResponse(gomock.Any(), "test-key", tc.status, gomock.Any(), gomock.Any()).Return(errors.New("write failed"))
			}
			handler := IdempotencyMiddleware(IdempotencyConfig{IdempotencyRepo: repo})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"result":"test"}`))
			}))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, idemTestRequest())
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestIdempotencySkipsReadsAndRejectsInvalidKey(t *testing.T) {
	handler := IdempotencyMiddleware(IdempotencyConfig{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method string
		key    string
		status int
	}{
		{http.MethodGet, "key", http.StatusNoContent},
		{http.MethodPost, "", http.StatusBadRequest},
		{http.MethodPost, "bad key", http.StatusBadRequest},
		{http.MethodPost, strings.Repeat("k", 129), http.StatusBadRequest},
	} {
		req := httptest.NewRequest(tc.method, "/", nil)
		req.Header.Set(IdempotencyKeyHeader, tc.key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s %q got status %d, want %d", tc.method, tc.key, rec.Code, tc.status)
		}
	}
}

func TestIdempotencyRequiresResolvedTenant(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/withdrawals", nil)
	req.Header.Set(IdempotencyKeyHeader, "tenant-required")
	req = req.WithContext(utils.WithUserID(req.Context(), uuid.NewString()))
	handler := IdempotencyMiddleware(IdempotencyConfig{})(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("request without tenant reached handler")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestIdempotencyOptionalHeaderCompatibility(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/withdrawals", nil)
	handler := IdempotencyMiddleware(IdempotencyConfig{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
}

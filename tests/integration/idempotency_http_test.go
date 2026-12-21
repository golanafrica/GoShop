package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	ideminfra "Goshop/infrastructure/idempotency"
	"Goshop/interfaces/middl"
	"Goshop/interfaces/utils"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func idempotencyTestRequest(handler http.Handler, shop *entity.Shop, userID, key, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set(middl.IdempotencyKeyHeader, key)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(utils.WithUserID(tenant.WithTenant(req.Context(), shop), userID))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestHTTPIdempotencyConcurrentReservation(t *testing.T) {
	require.NotNil(t, sharedDB)
	repo := ideminfra.NewPostgresIdempotencyRepository(sharedDB)
	key := uuid.NewString()
	userID := uuid.NewString()
	shop := &entity.Shop{ID: uuid.New()}
	t.Cleanup(func() {
		_, err := sharedDB.Exec("DELETE FROM idempotency_keys WHERE idempotency_key = $1", key)
		require.NoError(t, err)
	})

	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	const body = `[{"amount_cents":9007199254740993}]`
	handler := middl.IdempotencyMiddleware(middl.IdempotencyConfig{IdempotencyRepo: repo})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "not_cached=test")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(body))
	}))

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- idempotencyTestRequest(handler, shop, userID, key, "/api/orders/test/pay?foo=1", `{"amount":50}`)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not reserve the key")
	}

	second := idempotencyTestRequest(handler, shop, userID, key, "/api/orders/test/pay?foo=1", `{"amount":50}`)
	require.Equal(t, http.StatusConflict, second.Code)
	require.Contains(t, second.Body.String(), "IDEMPOTENCY_PENDING")
	require.EqualValues(t, 1, calls.Load())

	unblock()
	select {
	case first := <-firstDone:
		require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
		require.Equal(t, body, first.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not finish")
	}

	replay := idempotencyTestRequest(handler, shop, userID, key, "/api/orders/test/pay?foo=1", `{"amount":50}`)
	require.Equal(t, http.StatusCreated, replay.Code)
	require.Equal(t, "true", replay.Header().Get("X-Idempotent-Replayed"))
	require.Equal(t, body, replay.Body.String())
	require.Empty(t, replay.Header().Get("Set-Cookie"))
	require.EqualValues(t, 1, calls.Load())

	for _, tc := range []struct {
		name   string
		shop   *entity.Shop
		user   string
		target string
		body   string
		want   int
	}{
		{"different tenant", &entity.Shop{ID: uuid.New()}, userID, "/api/orders/test/pay?foo=1", `{"amount":50}`, http.StatusConflict},
		{"different user", shop, uuid.NewString(), "/api/orders/test/pay?foo=1", `{"amount":50}`, http.StatusForbidden},
		{"different path", shop, userID, "/api/orders/other/pay?foo=1", `{"amount":50}`, http.StatusConflict},
		{"different query", shop, userID, "/api/orders/test/pay?foo=2", `{"amount":50}`, http.StatusConflict},
		{"different body", shop, userID, "/api/orders/test/pay?foo=1", `{"amount":51}`, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := idempotencyTestRequest(handler, tc.shop, tc.user, key, tc.target, tc.body)
			require.Equal(t, tc.want, response.Code, response.Body.String())
			require.EqualValues(t, 1, calls.Load())
		})
	}

	_, err := sharedDB.Exec("UPDATE idempotency_keys SET expires_at = NOW() - INTERVAL '1 second' WHERE idempotency_key = $1", key)
	require.NoError(t, err)
	_, err = repo.PurgeExpiredResponses(context.Background())
	require.NoError(t, err)
	expired := idempotencyTestRequest(handler, shop, userID, key, "/api/orders/test/pay?foo=1", `{"amount":50}`)
	require.Equal(t, http.StatusConflict, expired.Code)
	require.Contains(t, expired.Body.String(), "IDEMPOTENCY_EXPIRED")
	require.EqualValues(t, 1, calls.Load())
}

func TestIdempotencyPendingReservationSurvivesExpiry(t *testing.T) {
	require.NotNil(t, sharedDB)
	repo := ideminfra.NewPostgresIdempotencyRepository(sharedDB)
	ctx := context.Background()
	key := uuid.NewString()
	t.Cleanup(func() {
		_, err := sharedDB.Exec("DELETE FROM idempotency_keys WHERE idempotency_key = $1", key)
		require.NoError(t, err)
	})
	pending := entity.NewIdempotencyKey(key, uuid.NewString(), "v2:test", []byte("body"), -time.Hour)
	require.NoError(t, repo.Create(ctx, pending))
	require.ErrorIs(t, repo.Create(ctx, pending), repository.ErrIdempotencyKeyExists)
	_, err := repo.PurgeExpiredResponses(ctx)
	require.NoError(t, err)
	existing, err := repo.FindByKey(ctx, key)
	require.NoError(t, err)
	require.NotNil(t, existing)
	require.Equal(t, entity.IdempotencyPendingStatus, existing.ResponseStatus)
	require.ErrorIs(t, repo.Create(ctx, pending), repository.ErrIdempotencyKeyExists)
	require.NoError(t, repo.UpdateResponse(ctx, key, 201, nil, map[string]interface{}{"raw_base64": "YQ=="}))
	require.Error(t, repo.UpdateResponse(ctx, key, 200, nil, nil))
}

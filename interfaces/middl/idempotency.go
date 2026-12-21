package middl

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

const (
	IdempotencyKeyHeader = "Idempotency-Key"
	DefaultTTL           = 24 * time.Hour
	maxIdempotencyKey    = 128
	maxIdempotencyBody   = 1 << 20
)

type IdempotencyConfig struct {
	IdempotencyRepo repository.IdempotencyRepository
	TTL             time.Duration
}

// responseRecorder buffers a bounded JSON API response until the durable
// reservation is finalized. It is not a streaming/websocket writer.
type responseRecorder struct {
	header     http.Header
	statusCode int
	body       bytes.Buffer
	overflow   bool
}

func newResponseRecorder(w http.ResponseWriter) *responseRecorder {
	return &responseRecorder{header: w.Header().Clone()}
}

func (r *responseRecorder) Header() http.Header { return r.header }

func (r *responseRecorder) WriteHeader(statusCode int) {
	if r.statusCode == 0 {
		r.statusCode = statusCode
	}
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if r.statusCode == 0 {
		r.WriteHeader(http.StatusOK)
	}
	if r.overflow || len(b) > maxIdempotencyBody-r.body.Len() {
		r.overflow = true
		return 0, errors.New("idempotency response exceeds storage limit")
	}
	return r.body.Write(b)
}

func (r *responseRecorder) status() int {
	if r.statusCode == 0 {
		return http.StatusOK
	}
	return r.statusCode
}

func (r *responseRecorder) send(w http.ResponseWriter) {
	for name := range w.Header() {
		w.Header().Del(name)
	}
	for name, values := range r.header {
		w.Header()[name] = append([]string(nil), values...)
	}
	w.WriteHeader(r.status())
	_, _ = w.Write(r.body.Bytes())
}

func idempotencyError(w http.ResponseWriter, code, message string, status int) {
	utils.WriteAppError(w, utils.NewAppError(code, message, status))
}

func idempotencyUnavailable(w http.ResponseWriter) {
	idempotencyError(w, "IDEMPOTENCY_STORAGE_UNAVAILABLE", "Idempotency storage unavailable; do not retry with a different key until the operation is verified", http.StatusServiceUnavailable)
}

// validIdempotencyKey accepts a single printable ASCII token, not whitespace
// or a comma-separated list. Use a new random key for each intentional action.
func validIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > maxIdempotencyKey {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 33 || key[i] > 126 || key[i] == ',' {
			return false
		}
	}
	return true
}

// IdempotencyMiddleware must be attached to opted-in tenant mutation routes
// AFTER authentication, tenant resolution and the route's permission guard.
func IdempotencyMiddleware(config IdempotencyConfig) func(http.Handler) http.Handler {
	if config.TTL <= 0 {
		config.TTL = DefaultTTL
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch && r.Method != http.MethodDelete {
				next.ServeHTTP(w, r)
				return
			}
			keys := r.Header.Values(IdempotencyKeyHeader)
			if len(keys) == 0 {
				// Existing clients remain compatible. Business idempotency remains
				// mandatory independently of this optional HTTP retry protection.
				next.ServeHTTP(w, r)
				return
			}
			if len(keys) != 1 || !validIdempotencyKey(keys[0]) {
				idempotencyError(w, "INVALID_IDEMPOTENCY_KEY", "Provide a single Idempotency-Key of 1 to 128 printable ASCII characters", http.StatusBadRequest)
				return
			}
			key := keys[0]
			ctx := r.Context()
			logger := zerolog.Ctx(ctx)
			userID, ok := utils.GetUserID(ctx)
			if !ok || userID == "" {
				idempotencyError(w, "IDEMPOTENCY_UNAUTHORIZED", "Authentication required", http.StatusUnauthorized)
				return
			}
			shop, err := tenant.FromContext(ctx)
			if err != nil || shop.ID == uuid.Nil {
				idempotencyError(w, "IDEMPOTENCY_TENANT_REQUIRED", "Resolved shop required", http.StatusForbidden)
				return
			}
			if config.IdempotencyRepo == nil {
				idempotencyUnavailable(w)
				return
			}

			var body []byte
			if r.Body != nil {
				limited := http.MaxBytesReader(w, r.Body, maxIdempotencyBody)
				defer limited.Close()
				body, err = io.ReadAll(limited)
				if err != nil {
					var tooLarge *http.MaxBytesError
					if errors.As(err, &tooLarge) {
						idempotencyError(w, "IDEMPOTENCY_BODY_TOO_LARGE", "Request body too large", http.StatusRequestEntityTooLarge)
					} else {
						idempotencyError(w, "IDEMPOTENCY_BODY_READ_ERROR", "Could not read request body", http.StatusBadRequest)
					}
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))

			// Keep the DB's global unique key as an additional collision guard:
			// same token + different user/shop/target/body = conflict, never replay.
			// Hash query and content type rather than store raw query parameters.
			targetHash := entity.HashRequestBody([]byte(r.URL.RawQuery + "\x00" + r.Header.Get("Content-Type")))
			endpoint := "v2:" + shop.ID.String() + ":" + r.Method + ":" + r.URL.EscapedPath() + ":" + targetHash
			reservation := entity.NewIdempotencyKey(key, userID, endpoint, body, config.TTL)

			// Atomic INSERT ON CONFLICT; only the successful creator executes.
			err = config.IdempotencyRepo.Create(ctx, reservation)
			if errors.Is(err, repository.ErrIdempotencyKeyExists) {
				existing, lookupErr := config.IdempotencyRepo.FindByKey(ctx, key)
				if lookupErr != nil || existing == nil {
					logger.Error().Err(lookupErr).Msg("Idempotency conflict lookup failed")
					idempotencyUnavailable(w)
					return
				}
				replayIdempotencyResponse(w, existing, reservation)
				return
			}
			if err != nil {
				logger.Error().Err(err).Msg("Idempotency reservation failed")
				idempotencyUnavailable(w)
				return
			}

			recorder := newResponseRecorder(w)
			next.ServeHTTP(recorder, r)
			status := recorder.status()

			// An uncertain operation stays permanently reserved, even after TTL.
			// The handler may have committed a write before a 5xx or a crash.
			if recorder.overflow || status < 200 || status > 599 {
				idempotencyUnavailable(w)
				return
			}
			if status >= 500 {
				recorder.send(w)
				return
			}

			// Store raw bytes (not decoded JSON numbers/maps) and only an allowlist
			// of response headers. Never persist cookies or auth headers.
			headers := make(map[string]string)
			for _, name := range []string{"Content-Type", "Location"} {
				if value := recorder.header.Get(name); value != "" {
					headers[name] = value
				}
			}
			responseBody := map[string]interface{}{
				"raw_base64": base64.StdEncoding.EncodeToString(recorder.body.Bytes()),
			}
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := config.IdempotencyRepo.UpdateResponse(persistCtx, key, status, headers, responseBody); err != nil {
				logger.Error().Err(err).Msg("Idempotency response finalization failed; reservation retained")
				idempotencyUnavailable(w)
				return
			}
			recorder.send(w)
		})
	}
}

func replayIdempotencyResponse(w http.ResponseWriter, existing, request *entity.IdempotencyKey) {
	if existing.UserID != request.UserID {
		idempotencyError(w, "IDEMPOTENCY_UNAUTHORIZED", "Key belongs to another user", http.StatusForbidden)
		return
	}
	if existing.Endpoint != request.Endpoint || existing.RequestHash != request.RequestHash {
		idempotencyError(w, "IDEMPOTENCY_CONFLICT", "Key was previously used for a different request or shop", http.StatusConflict)
		return
	}
	if existing.ResponseStatus == entity.IdempotencyPendingStatus {
		idempotencyError(w, "IDEMPOTENCY_PENDING", "Operation is in progress or requires reconciliation; do not submit it with a new key", http.StatusConflict)
		return
	}
	if existing.IsExpired() {
		idempotencyError(w, "IDEMPOTENCY_EXPIRED", "Replay window expired; verify the original operation before submitting a new one", http.StatusConflict)
		return
	}
	encoded, ok := existing.ResponseBody["raw_base64"].(string)
	if !ok || existing.ResponseStatus < 200 || existing.ResponseStatus >= 500 {
		idempotencyUnavailable(w)
		return
	}
	body, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(body) > maxIdempotencyBody {
		idempotencyUnavailable(w)
		return
	}
	for _, name := range []string{"Content-Type", "Location"} {
		if value := existing.ResponseHeaders[name]; value != "" {
			w.Header().Set(name, value)
		}
	}
	w.Header().Set("X-Idempotent-Replayed", "true")
	w.WriteHeader(existing.ResponseStatus)
	_, _ = w.Write(body)
}

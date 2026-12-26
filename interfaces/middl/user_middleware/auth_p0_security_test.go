package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"Goshop/domain/entity"
	mw "Goshop/interfaces/middl/user_middleware"
	iutils "Goshop/interfaces/utils"
	mockrepo "Goshop/mocks/repository"
	mockutils "Goshop/mocks/utils"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestAuthMiddleware_RejectsMissingJTIWhenSessionRepoConfigured(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockValidator := mockutils.NewMockJWTValidator(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	mockValidator.EXPECT().ValidateToken("valid-token").Return(jwt.MapClaims{
		"sub":  "user-1",
		"type": "access",
		"exp":  float64(time.Now().Add(time.Hour).Unix()),
		"role": "merchant",
	}, nil)

	handler := mw.NewAuthMiddleware(mw.AuthMiddlewareConfig{
		JWTValidator: mockValidator,
		SessionRepo:  mockSessionRepo,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestAuthMiddleware_RejectsSessionUserIDMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockValidator := mockutils.NewMockJWTValidator(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	mockValidator.EXPECT().ValidateToken("valid-token").Return(jwt.MapClaims{
		"sub":  "user-A",
		"jti":  "sess-1",
		"type": "access",
		"exp":  float64(time.Now().Add(time.Hour).Unix()),
		"role": "merchant",
	}, nil)

	mockSessionRepo.EXPECT().FindBySessionID(gomock.Any(), "sess-1").Return(&entity.UserSession{
		UserID: "user-B",
	}, nil)

	handler := mw.NewAuthMiddleware(mw.AuthMiddlewareConfig{
		JWTValidator: mockValidator,
		SessionRepo:  mockSessionRepo,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
}

func TestAuthMiddleware_MissingRoleDoesNotDefaultToMerchant(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockValidator := mockutils.NewMockJWTValidator(ctrl)

	mockValidator.EXPECT().ValidateToken("valid-token").Return(jwt.MapClaims{
		"sub":  "user-1",
		"type": "access",
		"exp":  float64(time.Now().Add(time.Hour).Unix()),
	}, nil)

	var gotRole string
	handler := mw.NewAuthMiddleware(mw.AuthMiddlewareConfig{
		JWTValidator: mockValidator,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRole, _ = iutils.UserRoleFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.NotEqual(t, "merchant", gotRole)
	assert.Empty(t, gotRole)
}

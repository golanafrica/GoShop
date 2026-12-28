package authusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	authusecase "Goshop/application/usecase/auth_usecase"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/entity"
	"Goshop/interfaces/utils"
	mockauthrepo "Goshop/mocks/auth_repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func createValidClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"type": "refresh",
		"sub":  "user-123",
		"jti":  "jti-abc-123",
		"role": "merchant",
	}
}

func createValidSession() *authentity.RefreshSession {
	return &authentity.RefreshSession{
		ID:        "jti-abc-123",
		UserID:    "user-123",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
		Revoked:   false,
		CreatedAt: time.Now(),
	}
}

func createRefreshUsecase(
	ctrl *gomock.Controller,
	mockRefreshRepo *mockauthrepo.MockRefreshSessionRepository,
	mockSessionRepo *mockrepo.MockUserSessionRepository,
	validateToken func(string) (jwt.MapClaims, error),
	generateAccess func(string, string) (string, error),
	generateRefresh func(string, string, string) (string, error),
) *authusecase.RefreshUsecase {
	mockTxManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	mockTxManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil).AnyTimes()
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()

	// WithTX renvoie le même mock pour que les EXPECT() suivants matchent
	mockRefreshRepo.EXPECT().WithTX(gomock.Any()).Return(mockRefreshRepo).AnyTimes()

	now := func() time.Time { return time.Now() }
	newJTI := func() string { return "new-jti-456" }

	// 🆕 PR-B FIX : Fournir des fonctions par défaut si nil est passé,
	// car la génération des tokens se fait maintenant AVANT la transaction.
	if generateAccess == nil {
		generateAccess = func(sub, role string) (string, error) { return "dummy-access", nil }
	}
	if generateRefresh == nil {
		generateRefresh = func(sub, jti, role string) (string, error) { return "dummy-refresh", nil }
	}

	return authusecase.NewRefreshUsecase(
		mockRefreshRepo,
		mockSessionRepo,
		mockTxManager,
		validateToken,
		generateAccess,
		generateRefresh,
		now,
		newJTI,
		7*24*time.Hour,
	)
}

func TestRefreshUsecase_InvalidToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	validateToken := func(token string) (jwt.MapClaims, error) {
		return nil, errors.New("invalid token")
	}

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, validateToken, nil, nil)

	access, refresh, err := uc.Execute(context.Background(), "invalid-token")
	assert.Error(t, err)
	assert.Empty(t, access)
	assert.Empty(t, refresh)
	assert.Equal(t, utils.ErrRefreshTokenInvalid, err)
}

func TestRefreshUsecase_InvalidTokenType(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	validateToken := func(token string) (jwt.MapClaims, error) {
		return jwt.MapClaims{"type": "access", "sub": "user-123", "jti": "jti-abc-123"}, nil
	}

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, validateToken, nil, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrTokenTypeInvalid, err)
}

func TestRefreshUsecase_MissingSub(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	validateToken := func(token string) (jwt.MapClaims, error) {
		return jwt.MapClaims{"type": "refresh", "jti": "jti-abc-123"}, nil
	}

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, validateToken, nil, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrInvalidPayload, err)
}

func TestRefreshUsecase_MissingJTI(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	validateToken := func(token string) (jwt.MapClaims, error) {
		return jwt.MapClaims{"type": "refresh", "sub": "user-123"}, nil
	}

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, validateToken, nil, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrTokenJTIInvalid, err)
}

func TestRefreshUsecase_SessionNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(nil, errors.New("not found"))

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrRefreshTokenNotFound, err)
}

func TestRefreshUsecase_SessionRevoked(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	s := createValidSession()
	s.Revoked = true
	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(s, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrRefreshTokenRevoked, err)
}

func TestRefreshUsecase_SessionExpired(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	s := createValidSession()
	s.ExpiresAt = time.Now().Add(-24 * time.Hour)
	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(s, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrRefreshTokenExpired, err)
}

func TestRefreshUsecase_UserIDMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	s := createValidSession()
	s.UserID = "other-user"
	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(s, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "mismatch")
}

func TestRefreshUsecase_RevokeError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(createValidSession(), nil)
	mockRefreshRepo.EXPECT().Revoke("jti-abc-123").Return(errors.New("db error"))
	mockSessionRepo.EXPECT().FindBySessionID(gomock.Any(), "jti-abc-123").Return(&entity.UserSession{SessionID: "jti-abc-123", UserID: "user-123", IsActive: true, ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrInternalServer, err)
}

func TestRefreshUsecase_CreateSessionError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo, func(string) (jwt.MapClaims, error) {
		return createValidClaims(), nil
	}, nil, nil)

	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(createValidSession(), nil)
	mockRefreshRepo.EXPECT().Revoke("jti-abc-123").Return(nil)
	mockRefreshRepo.EXPECT().Create(gomock.Any()).Return(errors.New("db error"))
	mockSessionRepo.EXPECT().FindBySessionID(gomock.Any(), "jti-abc-123").Return(&entity.UserSession{SessionID: "jti-abc-123", UserID: "user-123", IsActive: true, ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}, nil)

	_, _, err := uc.Execute(context.Background(), "valid-token")
	assert.Equal(t, utils.ErrInternalServer, err)
}

func TestRefreshUsecase_Success_WithRole(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)
	mockSessionRepo := mockrepo.NewMockUserSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, mockSessionRepo,
		func(string) (jwt.MapClaims, error) { return createValidClaims(), nil },
		func(sub, role string) (string, error) { return "new-access-token", nil },
		func(sub, jti, role string) (string, error) { return "new-refresh-token", nil },
	)

	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(createValidSession(), nil)
	mockRefreshRepo.EXPECT().Revoke("jti-abc-123").Return(nil)
	mockRefreshRepo.EXPECT().Create(gomock.Any()).Return(nil)
	mockSessionRepo.EXPECT().FindBySessionID(gomock.Any(), "jti-abc-123").Return(&entity.UserSession{SessionID: "jti-abc-123", UserID: "user-123", IsActive: true, ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}, nil)
	mockSessionRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mockSessionRepo.EXPECT().RevokeSession(gomock.Any(), "jti-abc-123", "user-123").Return(nil)

	access, refresh, err := uc.Execute(context.Background(), "valid-token")
	assert.NoError(t, err)
	assert.Equal(t, "new-access-token", access)
	assert.Equal(t, "new-refresh-token", refresh)
}

func TestRefreshUsecase_Success_NilSessionRepo(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRefreshRepo := mockauthrepo.NewMockRefreshSessionRepository(ctrl)

	uc := createRefreshUsecase(ctrl, mockRefreshRepo, nil,
		func(string) (jwt.MapClaims, error) { return createValidClaims(), nil },
		func(sub, role string) (string, error) { return "new-access-token", nil },
		func(sub, jti, role string) (string, error) { return "new-refresh-token", nil },
	)

	mockRefreshRepo.EXPECT().FindByID("jti-abc-123").Return(createValidSession(), nil)
	mockRefreshRepo.EXPECT().Revoke("jti-abc-123").Return(nil)
	mockRefreshRepo.EXPECT().Create(gomock.Any()).Return(nil)

	access, refresh, err := uc.Execute(context.Background(), "valid-token")
	assert.NoError(t, err)
	assert.Equal(t, "new-access-token", access)
	assert.Equal(t, "new-refresh-token", refresh)
}

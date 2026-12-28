package authusecase_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	authusecase "Goshop/application/usecase/auth_usecase"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"
	usermiddleware "Goshop/interfaces/middl/user_middleware"
	"Goshop/interfaces/utils"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type h05TxCtxKey struct{}

type h05FakeUoW struct {
	calls int
}

func (f *h05FakeUoW) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, h05TxCtxKey{}, "in-tx")
	return fn(txCtx)
}

type h05StubRefreshRepo struct {
	session     *authentity.RefreshSession
	revokeCtx   context.Context
	revokedID   string
	createCtx   context.Context
	createdSess *authentity.RefreshSession
}

var (
	_ authrepository.RefreshSessionRepository        = (*h05StubRefreshRepo)(nil)
	_ authrepository.RefreshSessionContextRepository = (*h05StubRefreshRepo)(nil)
)

func (s *h05StubRefreshRepo) Create(session *authentity.RefreshSession) error {
	panic("Create must not be called when UnitOfWork.WithinTx is active")
}

func (s *h05StubRefreshRepo) FindByID(id string) (*authentity.RefreshSession, error) {
	return s.session, nil
}

func (s *h05StubRefreshRepo) Revoke(id string) error {
	panic("Revoke must not be called when UnitOfWork.WithinTx is active")
}

func (s *h05StubRefreshRepo) WithTX(tx repository.Tx) authrepository.RefreshSessionRepository {
	panic("WithTX must not be called when UnitOfWork.WithinTx is active")
}

func (s *h05StubRefreshRepo) RevokeContext(ctx context.Context, id string) error {
	s.revokeCtx = ctx
	s.revokedID = id
	return nil
}

func (s *h05StubRefreshRepo) CreateContext(ctx context.Context, session *authentity.RefreshSession) error {
	s.createCtx = ctx
	s.createdSess = session
	return nil
}

type h05MemSessionRepo struct {
	repository.UserSessionRepository
	mu        sync.RWMutex
	sessions  map[string]*entity.UserSession
	createCtx context.Context
	revokeCtx context.Context
	createdID string
	revokedID string
}

func newH05MemSessionRepo(initial ...*entity.UserSession) *h05MemSessionRepo {
	m := make(map[string]*entity.UserSession, len(initial))
	for _, s := range initial {
		cp := *s
		m[s.SessionID] = &cp
	}
	return &h05MemSessionRepo{sessions: m}
}

func (r *h05MemSessionRepo) Create(ctx context.Context, session *entity.UserSession) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.sessions[session.SessionID]; exists {
		return repository.ErrSessionAlreadyExists
	}
	cp := *session
	r.sessions[session.SessionID] = &cp
	r.createCtx = ctx
	r.createdID = session.SessionID
	return nil
}

func (r *h05MemSessionRepo) FindBySessionID(ctx context.Context, sessionID string) (*entity.UserSession, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[sessionID]
	if !ok {
		return nil, repository.ErrSessionNotFound
	}
	cp := *s
	return &cp, nil
}

func (r *h05MemSessionRepo) RevokeSession(ctx context.Context, sessionID string, revokedBy string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[sessionID]
	if !ok {
		return repository.ErrSessionNotFound
	}
	s.MarkRevoked(revokedBy)
	r.revokeCtx = ctx
	r.revokedID = sessionID
	return nil
}

func (r *h05MemSessionRepo) UpdateLastActivity(ctx context.Context, sessionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.sessions[sessionID]; ok {
		s.UpdateLastActivity()
	}
	return nil
}

func TestRefreshUsecase_H05_AccessTokenAcceptedByAuthMiddleware(t *testing.T) {
	utils.InitJWT("test-h05-jwt-secret-key")

	const (
		userID = "user-h05"
		role   = "merchant"
		oldJTI = "old-jti-h05"
		newJTI = "new-jti-h05"
	)

	now := time.Now()
	oldRefreshToken, err := utils.GenerateRefreshToken(userID, oldJTI, role)
	require.NoError(t, err)

	refreshRepo := &h05StubRefreshRepo{
		session: &authentity.RefreshSession{
			ID:        oldJTI,
			UserID:    userID,
			ExpiresAt: now.Add(7 * 24 * time.Hour),
			Revoked:   false,
			CreatedAt: now,
		},
	}

	memSessionRepo := newH05MemSessionRepo(&entity.UserSession{
		UserID:    userID,
		SessionID: oldJTI,
		IsActive:  true,
		CreatedAt: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	})

	uow := &h05FakeUoW{}

	uc := authusecase.NewRefreshUsecase(
		refreshRepo,
		memSessionRepo,
		nil,
		utils.ValidateToken,
		utils.GenerateAccessToken,
		utils.GenerateRefreshToken,
		func() time.Time { return now },
		func() string { return newJTI },
		7*24*time.Hour,
	).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession).WithUnitOfWork(uow)

	accessToken, refreshToken, err := uc.Execute(context.Background(), oldRefreshToken)
	require.NoError(t, err)
	assert.NotEmpty(t, accessToken)
	assert.NotEmpty(t, refreshToken)
	assert.Equal(t, 1, uow.calls)

	assert.Equal(t, newJTI, memSessionRepo.createdID)
	require.NotNil(t, memSessionRepo.createCtx)
	assert.Equal(t, "in-tx", memSessionRepo.createCtx.Value(h05TxCtxKey{}))

	assert.Equal(t, oldJTI, memSessionRepo.revokedID)
	require.NotNil(t, memSessionRepo.revokeCtx)
	assert.Equal(t, "in-tx", memSessionRepo.revokeCtx.Value(h05TxCtxKey{}))

	oldSess, err := memSessionRepo.FindBySessionID(context.Background(), oldJTI)
	require.NoError(t, err)
	assert.False(t, oldSess.IsActive)
	assert.NotNil(t, oldSess.RevokedAt)

	newSess, err := memSessionRepo.FindBySessionID(context.Background(), newJTI)
	require.NoError(t, err)
	assert.True(t, newSess.IsActive)
	assert.Equal(t, userID, newSess.UserID)

	mw := usermiddleware.NewAuthMiddleware(usermiddleware.AuthMiddlewareConfig{
		SessionRepo: memSessionRepo,
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestRefreshUsecase_H05_RejectsRevokedUserSession(t *testing.T) {
	utils.InitJWT("test-h05-jwt-secret-key")

	const (
		userID = "user-h05"
		role   = "merchant"
		oldJTI = "old-jti-h05-revoked"
		newJTI = "new-jti-h05-unused"
	)

	now := time.Now()
	revokedAt := now.Add(-time.Minute)
	oldRefreshToken, err := utils.GenerateRefreshToken(userID, oldJTI, role)
	require.NoError(t, err)

	refreshRepo := &h05StubRefreshRepo{
		session: &authentity.RefreshSession{
			ID:        oldJTI,
			UserID:    userID,
			ExpiresAt: now.Add(7 * 24 * time.Hour),
			Revoked:   false,
			CreatedAt: now,
		},
	}

	memSessionRepo := newH05MemSessionRepo(&entity.UserSession{
		UserID:    userID,
		SessionID: oldJTI,
		IsActive:  false,
		RevokedAt: &revokedAt,
		CreatedAt: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	})

	uow := &h05FakeUoW{}

	uc := authusecase.NewRefreshUsecase(
		refreshRepo,
		memSessionRepo,
		nil,
		utils.ValidateToken,
		utils.GenerateAccessToken,
		utils.GenerateRefreshToken,
		func() time.Time { return now },
		func() string { return newJTI },
		7*24*time.Hour,
	).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession).WithUnitOfWork(uow)

	accessToken, refreshToken, err := uc.Execute(context.Background(), oldRefreshToken)
	assert.Error(t, err)
	assert.Empty(t, accessToken)
	assert.Empty(t, refreshToken)
	assert.Equal(t, 0, uow.calls)
}

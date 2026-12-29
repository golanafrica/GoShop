package authusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	authusecase "Goshop/application/usecase/auth_usecase"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/entity"
	userentity "Goshop/domain/entity/user_entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type v621FakeUoW struct {
	calls int
}

func (f *v621FakeUoW) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	return fn(ctx)
}

type v621StubRefreshRepo struct {
	session     *authentity.RefreshSession
	revokeCalls int
	createCalls int
}

var (
	_ authrepository.RefreshSessionRepository        = (*v621StubRefreshRepo)(nil)
	_ authrepository.RefreshSessionContextRepository = (*v621StubRefreshRepo)(nil)
)

func (s *v621StubRefreshRepo) Create(session *authentity.RefreshSession) error {
	panic("Create must not be called when UnitOfWork.WithinTx is active")
}

func (s *v621StubRefreshRepo) FindByID(id string) (*authentity.RefreshSession, error) {
	return s.session, nil
}

func (s *v621StubRefreshRepo) Revoke(id string) error {
	panic("Revoke must not be called when UnitOfWork.WithinTx is active")
}

func (s *v621StubRefreshRepo) WithTX(tx repository.Tx) authrepository.RefreshSessionRepository {
	panic("WithTX must not be called when UnitOfWork.WithinTx is active")
}

func (s *v621StubRefreshRepo) RevokeContext(ctx context.Context, id string) error {
	s.revokeCalls++
	return nil
}

func (s *v621StubRefreshRepo) CreateContext(ctx context.Context, session *authentity.RefreshSession) error {
	s.createCalls++
	return nil
}

type v621AtomicSessionRepo struct {
	repository.UserSessionRepository
	oldSession        *entity.UserSession
	revokeActiveErr   error
	callOrder         []string
	revokeActiveCalls int
	createCalls       int
}

var (
	_ repository.UserSessionRepository    = (*v621AtomicSessionRepo)(nil)
	_ repository.AtomicUserSessionRevoker = (*v621AtomicSessionRepo)(nil)
)

func (r *v621AtomicSessionRepo) FindBySessionID(ctx context.Context, sessionID string) (*entity.UserSession, error) {
	if r.oldSession == nil || r.oldSession.SessionID != sessionID {
		return nil, repository.ErrSessionNotFound
	}
	cp := *r.oldSession
	return &cp, nil
}

func (r *v621AtomicSessionRepo) RevokeActiveSession(ctx context.Context, sessionID, userID string) error {
	r.revokeActiveCalls++
	r.callOrder = append(r.callOrder, "RevokeActiveSession")
	if r.revokeActiveErr != nil {
		return r.revokeActiveErr
	}
	return nil
}

func (r *v621AtomicSessionRepo) RevokeSession(ctx context.Context, sessionID, revokedBy string) error {
	r.callOrder = append(r.callOrder, "RevokeSession")
	return errors.New("unexpected non-atomic RevokeSession call")
}

func (r *v621AtomicSessionRepo) Create(ctx context.Context, session *entity.UserSession) error {
	r.createCalls++
	r.callOrder = append(r.callOrder, "Create")
	return nil
}

type v621StubUserRepo struct {
	user *userentity.UserEntity
	err  error
}

func (r *v621StubUserRepo) FindUserByID(id string) (*userentity.UserEntity, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.user, nil
}

func TestRefreshUsecase_RevokeActiveSessionOrderAndConflict(t *testing.T) {
	now := time.Now()
	const (
		userID = "user-v621"
		oldJTI = "old-jti-v621"
		newJTI = "new-jti-v621"
	)

	makeUC := func(sessionRepo *v621AtomicSessionRepo) (*authusecase.RefreshUsecase, *v621StubRefreshRepo, *v621FakeUoW) {
		refreshRepo := &v621StubRefreshRepo{
			session: &authentity.RefreshSession{
				ID:        oldJTI,
				UserID:    userID,
				ExpiresAt: now.Add(24 * time.Hour),
				Revoked:   false,
				CreatedAt: now,
			},
		}
		uow := &v621FakeUoW{}
		uc := authusecase.NewRefreshUsecase(
			refreshRepo,
			sessionRepo,
			nil,
			func(token string) (jwt.MapClaims, error) {
				return jwt.MapClaims{
					"type": "refresh",
					"sub":  userID,
					"jti":  oldJTI,
					"role": "merchant",
				}, nil
			},
			func(u, r string) (string, error) { return "access-" + r, nil },
			func(u, j, r string) (string, error) { return "refresh-" + r, nil },
			func() time.Time { return now },
			func() string { return newJTI },
			24*time.Hour,
		).WithAccessTokenGeneratorWithSession(func(u, r, s string) (string, error) {
			return "access-" + r + "-" + s, nil
		}).WithUnitOfWork(uow)
		return uc, refreshRepo, uow
	}

	t.Run("nominal calls RevokeActiveSession before Create", func(t *testing.T) {
		sessionRepo := &v621AtomicSessionRepo{
			oldSession: &entity.UserSession{
				UserID:    userID,
				SessionID: oldJTI,
				IsActive:  true,
				CreatedAt: now,
				ExpiresAt: now.Add(24 * time.Hour),
			},
		}
		uc, _, uow := makeUC(sessionRepo)

		access, refresh, err := uc.Execute(context.Background(), "old-token")
		require.NoError(t, err)
		assert.NotEmpty(t, access)
		assert.NotEmpty(t, refresh)
		assert.Equal(t, 1, uow.calls)
		assert.Equal(t, []string{"RevokeActiveSession", "Create"}, sessionRepo.callOrder)
	})

	t.Run("concurrent conflict stops Create when RevokeActiveSession returns ErrSessionNotFound", func(t *testing.T) {
		sessionRepo := &v621AtomicSessionRepo{
			oldSession: &entity.UserSession{
				UserID:    userID,
				SessionID: oldJTI,
				IsActive:  true,
				CreatedAt: now,
				ExpiresAt: now.Add(24 * time.Hour),
			},
			revokeActiveErr: repository.ErrSessionNotFound,
		}
		uc, _, _ := makeUC(sessionRepo)

		access, refresh, err := uc.Execute(context.Background(), "old-token")
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrSessionNotFound)
		assert.Empty(t, access)
		assert.Empty(t, refresh)
		assert.Equal(t, 1, sessionRepo.revokeActiveCalls)
		assert.Equal(t, 0, sessionRepo.createCalls)
	})
}

func TestRefreshUsecase_ReloadsUserRoleAndBlocksInactive(t *testing.T) {
	now := time.Now()
	const (
		userID = "user-v621-r2"
		oldJTI = "old-jti-v621-r2"
		newJTI = "new-jti-v621-r2"
	)

	makeFixtures := func(user *userentity.UserEntity) (*authusecase.RefreshUsecase, *v621AtomicSessionRepo, *string, *string) {
		var accessRole, refreshRole string
		refreshRepo := &v621StubRefreshRepo{
			session: &authentity.RefreshSession{
				ID:        oldJTI,
				UserID:    userID,
				ExpiresAt: now.Add(24 * time.Hour),
				Revoked:   false,
				CreatedAt: now,
			},
		}
		sessionRepo := &v621AtomicSessionRepo{
			oldSession: &entity.UserSession{
				UserID:    userID,
				SessionID: oldJTI,
				IsActive:  true,
				CreatedAt: now,
				ExpiresAt: now.Add(24 * time.Hour),
			},
		}
		uow := &v621FakeUoW{}
		uc := authusecase.NewRefreshUsecase(
			refreshRepo,
			sessionRepo,
			nil,
			func(token string) (jwt.MapClaims, error) {
				return jwt.MapClaims{
					"type": "refresh",
					"sub":  userID,
					"jti":  oldJTI,
					"role": "admin",
				}, nil
			},
			func(u, r string) (string, error) {
				accessRole = r
				return "access-" + r, nil
			},
			func(u, j, r string) (string, error) {
				refreshRole = r
				return "refresh-" + r, nil
			},
			func() time.Time { return now },
			func() string { return newJTI },
			24*time.Hour,
		).WithAccessTokenGeneratorWithSession(func(u, r, s string) (string, error) {
			accessRole = r
			return "access-" + r + "-" + s, nil
		}).WithUserRepository(&v621StubUserRepo{user: user}).WithUnitOfWork(uow)
		return uc, sessionRepo, &accessRole, &refreshRole
	}

	t.Run("reloads updated role from user repository", func(t *testing.T) {
		uc, sessionRepo, accessRole, refreshRole := makeFixtures(&userentity.UserEntity{
			ID:     userID,
			Role:   "merchant",
			Active: true,
			Status: userentity.StatusActive,
		})

		access, refresh, err := uc.Execute(context.Background(), "old-admin-jwt")
		require.NoError(t, err)
		assert.NotEmpty(t, access)
		assert.NotEmpty(t, refresh)
		assert.Equal(t, "merchant", *accessRole)
		assert.Equal(t, "merchant", *refreshRole)
		assert.Equal(t, 1, sessionRepo.revokeActiveCalls)
		assert.Equal(t, 1, sessionRepo.createCalls)
	})

	t.Run("blocks suspended user before revocation or creation", func(t *testing.T) {
		uc, sessionRepo, _, _ := makeFixtures(&userentity.UserEntity{
			ID:     userID,
			Role:   "merchant",
			Active: true,
			Status: userentity.StatusSuspended,
		})

		access, refresh, err := uc.Execute(context.Background(), "old-admin-jwt")
		require.Error(t, err)
		assert.Empty(t, access)
		assert.Empty(t, refresh)
		assert.Equal(t, 0, sessionRepo.revokeActiveCalls)
		assert.Equal(t, 0, sessionRepo.createCalls)
	})

	t.Run("blocks inactive user before revocation or creation", func(t *testing.T) {
		uc, sessionRepo, _, _ := makeFixtures(&userentity.UserEntity{
			ID:     userID,
			Role:   "merchant",
			Active: false,
			Status: userentity.StatusActive,
		})

		access, refresh, err := uc.Execute(context.Background(), "old-admin-jwt")
		require.Error(t, err)
		assert.Empty(t, access)
		assert.Empty(t, refresh)
		assert.Equal(t, 0, sessionRepo.revokeActiveCalls)
		assert.Equal(t, 0, sessionRepo.createCalls)
	})
}

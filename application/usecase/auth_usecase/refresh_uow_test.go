package authusecase_test

import (
	"context"
	"testing"
	"time"

	authusecase "Goshop/application/usecase/auth_usecase"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type refreshTxCtxKey struct{}

type fakeRefreshUoW struct {
	calls int
}

func (f *fakeRefreshUoW) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, refreshTxCtxKey{}, "in-tx")
	return fn(txCtx)
}

type panicRefreshTxManager struct{}

func (p *panicRefreshTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	panic("BeginTx must not be called when UnitOfWork.WithinTx is active")
}

type stubRefreshSessionRepo struct {
	session      *authentity.RefreshSession
	revokeCtx    context.Context
	revokedID    string
	createCtx    context.Context
	createdSess  *authentity.RefreshSession
	withTXCalled bool
}

var (
	_ authrepository.RefreshSessionRepository        = (*stubRefreshSessionRepo)(nil)
	_ authrepository.RefreshSessionContextRepository = (*stubRefreshSessionRepo)(nil)
)

func (s *stubRefreshSessionRepo) Create(session *authentity.RefreshSession) error {
	panic("Create must not be called when UnitOfWork.WithinTx is active")
}

func (s *stubRefreshSessionRepo) FindByID(id string) (*authentity.RefreshSession, error) {
	return s.session, nil
}

func (s *stubRefreshSessionRepo) Revoke(id string) error {
	panic("Revoke must not be called when UnitOfWork.WithinTx is active")
}

func (s *stubRefreshSessionRepo) WithTX(tx repository.Tx) authrepository.RefreshSessionRepository {
	s.withTXCalled = true
	panic("WithTX must not be called when UnitOfWork.WithinTx is active")
}

func (s *stubRefreshSessionRepo) RevokeContext(ctx context.Context, id string) error {
	s.revokeCtx = ctx
	s.revokedID = id
	return nil
}

func (s *stubRefreshSessionRepo) CreateContext(ctx context.Context, session *authentity.RefreshSession) error {
	s.createCtx = ctx
	s.createdSess = session
	return nil
}

func TestRefreshUsecase_WithinTx(t *testing.T) {
	fakeUoW := &fakeRefreshUoW{}
	repo := &stubRefreshSessionRepo{
		session: createValidSession(),
	}

	uc := authusecase.NewRefreshUsecase(
		repo,
		nil,
		&panicRefreshTxManager{},
		func(string) (jwt.MapClaims, error) { return createValidClaims(), nil },
		func(sub, role string) (string, error) { return "new-access-token", nil },
		func(sub, jti, role string) (string, error) { return "new-refresh-token", nil },
		func() time.Time { return time.Now() },
		func() string { return "new-jti-456" },
		7*24*time.Hour,
	).WithUnitOfWork(fakeUoW)

	access, refresh, err := uc.Execute(context.Background(), "valid-token")

	require.NoError(t, err)
	assert.Equal(t, "new-access-token", access)
	assert.Equal(t, "new-refresh-token", refresh)

	assert.Equal(t, 1, fakeUoW.calls)
	assert.False(t, repo.withTXCalled)

	assert.Equal(t, "jti-abc-123", repo.revokedID)
	require.NotNil(t, repo.revokeCtx)
	assert.Equal(t, "in-tx", repo.revokeCtx.Value(refreshTxCtxKey{}))

	require.NotNil(t, repo.createdSess)
	assert.Equal(t, "new-jti-456", repo.createdSess.ID)
	assert.Equal(t, "user-123", repo.createdSess.UserID)
	require.NotNil(t, repo.createCtx)
	assert.Equal(t, "in-tx", repo.createCtx.Value(refreshTxCtxKey{}))
}

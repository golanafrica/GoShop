package authrepository

import (
	"context"

	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/repository"
)

//go:generate mockgen -destination=../../../mocks/auth_repository/mock_refresh_session_repository.go -package=auth_repository . RefreshSessionRepository

type RefreshSessionRepository interface {
	Create(session *authentity.RefreshSession) error
	FindByID(id string) (*authentity.RefreshSession, error)
	Revoke(id string) error
	WithTX(tx repository.Tx) RefreshSessionRepository // 🆕 PR-136
}

// RefreshSessionContextRepository is an optional extension implemented by
// context-aware RefreshSessionRepository backends to participate in
// UnitOfWork.WithinTx transactions via context propagation.
type RefreshSessionContextRepository interface {
	CreateContext(ctx context.Context, session *authentity.RefreshSession) error
	RevokeContext(ctx context.Context, id string) error
}

package authrefreshrepositoryinfra

import (
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"
	"Goshop/infrastructure/postgres"
	"context"
	"database/sql"
	"fmt"
	"time"
)

type RefreshSessionPostgres struct {
	db *sql.DB
	tx repository.Tx
}

func NewRefreshSessionPostgres(db *sql.DB) authrepository.RefreshSessionRepository {
	return &RefreshSessionPostgres{db: db}
}

func (r *RefreshSessionPostgres) WithTX(tx repository.Tx) authrepository.RefreshSessionRepository {
	return &RefreshSessionPostgres{db: r.db, tx: tx}
}

func (r *RefreshSessionPostgres) execContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	if r.tx != nil {
		return r.tx.ExecContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.ExecContext(ctx, query, args...)
	}
	return r.db.ExecContext(ctx, query, args...)
}

func (r *RefreshSessionPostgres) queryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	if r.tx != nil {
		return r.tx.QueryRowContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...)
	}
	return r.db.QueryRowContext(ctx, query, args...)
}

func (r *RefreshSessionPostgres) Create(session *authentity.RefreshSession) error {
	return r.CreateContext(context.Background(), session)
}

func (r *RefreshSessionPostgres) CreateContext(ctx context.Context, session *authentity.RefreshSession) error {
	query := `
		INSERT INTO refresh_sessions (id, user_id, expires_at, revoked, created_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET revoked = EXCLUDED.revoked, expires_at = EXCLUDED.expires_at
	`
	_, err := r.execContext(ctx, query, session.ID, session.UserID, session.ExpiresAt.UTC(), session.Revoked, session.CreatedAt.UTC())
	return err
}

func (r *RefreshSessionPostgres) FindByID(id string) (*authentity.RefreshSession, error) {
	query := `
		SELECT id, user_id, expires_at, revoked, created_at
		FROM refresh_sessions
		WHERE id = $1
	`
	row := r.queryRowContext(context.Background(), query, id)
	var s authentity.RefreshSession
	var expiresAt time.Time
	var createdAt time.Time
	if err := row.Scan(&s.ID, &s.UserID, &expiresAt, &s.Revoked, &createdAt); err != nil {
		return nil, err
	}
	s.ExpiresAt = expiresAt
	s.CreatedAt = createdAt
	return &s, nil
}

func (r *RefreshSessionPostgres) Revoke(id string) error {
	return r.RevokeContext(context.Background(), id)
}

func (r *RefreshSessionPostgres) RevokeContext(ctx context.Context, id string) error {
	query := `
		UPDATE refresh_sessions
		SET revoked = true
		WHERE id = $1
		  AND revoked = false
		  AND expires_at > NOW()
	`
	res, err := r.execContext(ctx, query, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("refresh session not found, already revoked, or expired: %s", id)
	}
	return nil
}

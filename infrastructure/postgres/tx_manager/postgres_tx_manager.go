package txmanager

import (
	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var _ repository.UnitOfWork = (*TxManagerPostgresInfra)(nil)

type TxManagerPostgresInfra struct {
	db *sql.DB
}

func NewTxManagerPostgresInfra(db *sql.DB) *TxManagerPostgresInfra {
	return &TxManagerPostgresInfra{db: db}
}

func (tmp *TxManagerPostgresInfra) BeginTx(ctx context.Context) (repository.Tx, error) {
	tx, err := tmp.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}

	return postgres.NewSqlTx(tx), nil
}

// WithinTx exécute fn dans une transaction SQL atomique propagée via le contexte.
// Si une transaction est déjà présente dans ctx, fn la réutilise sans ouvrir une seconde connexion.
func (tmp *TxManagerPostgresInfra) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) (err error) {
	if fn == nil {
		return errors.New("within tx callback cannot be nil")
	}

	// Réutilisation sûre en cas d'appel imbriqué dans une transaction active
	if postgres.TxFromContext(ctx) != nil {
		return fn(ctx)
	}

	tx, err := tmp.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, fmt.Errorf("rollback tx: %w", rbErr))
			}
		}
	}()

	txCtx := postgres.WithTxContext(ctx, tx)
	if err = fn(txCtx); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}

	return nil
}

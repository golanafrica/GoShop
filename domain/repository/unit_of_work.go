package repository

import "context"

// UnitOfWork exécute fn dans une transaction atomique sans exposer database/sql au domaine.
// Si fn retourne une erreur ou panique, la transaction est annulée (Rollback).
// Si fn retourne nil, la transaction est validée (Commit).
type UnitOfWork interface {
	WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error
}

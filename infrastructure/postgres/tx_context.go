package postgres

import (
	"context"

	"Goshop/domain/repository"
)

type txContextKey struct{}

// WithTxContext attache une transaction SQL active au contexte pour les repositories participants.
func WithTxContext(ctx context.Context, tx repository.Tx) context.Context {
	if tx == nil {
		return ctx
	}
	return context.WithValue(ctx, txContextKey{}, tx)
}

// TxFromContext retourne la transaction SQL attachée au contexte par WithinTx, ou nil si absente.
func TxFromContext(ctx context.Context) repository.Tx {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(txContextKey{}).(repository.Tx)
	return tx
}

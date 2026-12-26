package postgres

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTxContext_RoundTrip(t *testing.T) {
	assert.Nil(t, TxFromContext(context.Background()))

	ctxNilTx := WithTxContext(context.Background(), nil)
	assert.Nil(t, TxFromContext(ctxNilTx))

	tx := NewSqlTx(nil)
	ctxWithTx := WithTxContext(context.Background(), tx)
	assert.Equal(t, tx, TxFromContext(ctxWithTx))
}

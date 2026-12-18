package repository

import (
	"context"

	"Goshop/domain/entity"
)

// A separate interface: a tariff/balance reader MUST NOT implement the
// guarantee reader merely by reinterpreting a point-in-time balance.
type RefundPayoutIndicativeFundingReader interface {
	ReadRefundPayoutIndicativeFunding(context.Context, entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error)
}

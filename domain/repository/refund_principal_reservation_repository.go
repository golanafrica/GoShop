package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundPrincipalReview = errors.New("refund principal funding requires review")
var ErrRefundPrincipalInsufficient = errors.New("insufficient merchant funds for refund principal")

type RefundPrincipalReservationRepository interface {
	ReserveRefundPrincipal(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*entity.RefundPrincipalReservation, error)
}

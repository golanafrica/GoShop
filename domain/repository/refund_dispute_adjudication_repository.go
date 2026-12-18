package repository

import (
	"context"
	"errors"
	"time"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

var ErrRefundAdjudicationNotFound = errors.New("refund adjudication not found")

// The admin identity is obtained from authentication, not the request body.
// No caller-provided payment, shop, refund or payout destination is accepted.
type RefundDisputeAdjudicationInput struct {
	DisputeID      uuid.UUID
	ActorID        uuid.UUID
	AmountCents    int64
	OutgoingFeeCap int64
	Reason         string
	FeeBasis       string
}

// A recorded finding is distinct from a settled dispute and a paid refund.
type RefundDisputeAdjudication struct {
	DisputeID      uuid.UUID                  `json:"dispute_id"`
	RefundID       uuid.UUID                  `json:"refund_id"`
	PaymentID      uuid.UUID                  `json:"payment_id"`
	ShopID         uuid.UUID                  `json:"shop_id"`
	DecidedBy      uuid.UUID                  `json:"decided_by"`
	Reason         string                     `json:"reason"`
	FeeBasis       string                     `json:"fee_basis"`
	AmountCents    int64                      `json:"amount_cents"`
	OutgoingFeeCap int64                      `json:"outgoing_fee_cap_cents"`
	DecidedAt      time.Time                  `json:"decided_at"`
	DisputeStatus  entity.DisputeStatus       `json:"dispute_status"`
	RefundStatus   entity.PaymentRefundStatus `json:"refund_status"`
	Resolution     string                     `json:"resolution"`
	DispatchAllowed bool                      `json:"dispatch_allowed"`
}

type RefundDisputeAdjudicationRepository interface {
	AdjudicateRefundDispute(context.Context, RefundDisputeAdjudicationInput) (*RefundDisputeAdjudication, error)
	GetRefundDisputeAdjudication(context.Context, uuid.UUID, uuid.UUID) (*RefundDisputeAdjudication, error)
	HasActiveRefundDisputeAdjudication(context.Context, uuid.UUID) (bool, error)
}

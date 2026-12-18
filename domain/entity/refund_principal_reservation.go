package entity

import (
	"time"

	"github.com/google/uuid"
)

// A principal-only internal hold. Neither fee coverage nor external project
// liquidity is established, and dispatch is forbidden.
type RefundPrincipalReservation struct {
	RefundID                uuid.UUID
	PaymentID               uuid.UUID
	OrderID                 uuid.UUID
	EscrowID                uuid.UUID
	ShopID                  uuid.UUID
	PrincipalCents          int64
	EscrowContributionCents int64
	MerchantHoldCents       int64
	GrossCents              int64
	OriginalFeesCents       int64
	OriginalCommissionCents int64
	CommissionReversalCents int64
	Status                  string
	ReservedBy              uuid.UUID
	ReservedAt              time.Time
}

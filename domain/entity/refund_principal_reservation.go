package entity

import (
	"time"

	"github.com/google/uuid"
)

// Internal principal and approved outgoing fee ceiling hold. Actual provider
// fees and external liquidity are not established; dispatch is forbidden.
type RefundPrincipalReservation struct {
	RefundID                uuid.UUID
	PaymentID               uuid.UUID
	OrderID                 uuid.UUID
	EscrowID                uuid.UUID
	ShopID                  uuid.UUID
	PrincipalCents          int64
	EscrowContributionCents int64
	MerchantHoldCents       int64
	MerchantFeeHoldCents    int64
	EscrowAlreadyReleased   bool
	FaultDecisionID          uuid.NullUUID
	GrossCents              int64
	OriginalFeesCents       int64
	OriginalCommissionCents int64
	CommissionReversalCents int64
	Status                  string
	ReservedBy              uuid.UUID
	ReservedAt              time.Time
}

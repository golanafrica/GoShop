package entity

import (
	"time"

	"github.com/google/uuid"
)

const (
	RefundPayoutClaimPrepared = "prepared"
	RefundPayoutClaimUncertain = "submission_uncertain"
	RefundPayoutClaimCancelled = "cancelled_unsubmitted"
)

// Internal durable fence. No provider ID and no permission to call a
// provider: even a committed sandbox uncertainty marker is not a payout.
type RefundPayoutDispatchClaim struct {
	ID uuid.UUID
	RefundID uuid.UUID
	PaymentID uuid.UUID
	ShopID uuid.UUID
	Status string
	ClaimedAt time.Time
	SubmissionStartedAt *time.Time
	DispatchAllowed bool
}

package entity

import (
	"time"
	"strings"

	"github.com/google/uuid"
)

type PaymentRefundStatus string

const (
	// Requested is a durable unsubmitted intent; an escrow may be protected but no cash-out or settlement has occurred.
	PaymentRefundRequested PaymentRefundStatus = "requested"
	PaymentRefundCancelled PaymentRefundStatus = "cancelled"
	PaymentRefundPending                PaymentRefundStatus = "pending"
	PaymentRefundCompleted              PaymentRefundStatus = "completed"
	PaymentRefundFailed                 PaymentRefundStatus = "failed"
	PaymentRefundReconciliationRequired PaymentRefundStatus = "reconciliation_required"
)

const (
	RefundFundingUnassessed = "unassessed"
	RefundFundingEscrowProtected = "escrow_protected"
	RefundFundingReviewRequired = "review_required"
)

type PaymentRefund struct {
	ID             uuid.UUID
	PaymentID      uuid.UUID
	ShopID         uuid.UUID
	AmountCents    int64
	Status         PaymentRefundStatus
	Reason         string
	IdempotencyKey string
	RequestedFull  bool
	FundingStatus string
	ProtectedEscrowCents int64
	ProviderRef    *string
	ProviderError  *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	CancelledAt    *time.Time
	CancelledBy    *uuid.UUID
}
// IsValid reports whether s is a recognized PaymentRefundStatus.
func (s PaymentRefundStatus) IsValid() bool {
	switch s {
	case PaymentRefundRequested,
		PaymentRefundCancelled,
		PaymentRefundPending,
		PaymentRefundCompleted,
		PaymentRefundFailed,
		PaymentRefundReconciliationRequired:
		return true
	default:
		return false
	}
}

// IsOpen reports whether the refund is still in an open (non-terminal) state.
func (r *PaymentRefund) IsOpen() bool {
	if r == nil {
		return false
	}
	switch r.Status {
	case PaymentRefundRequested,
		PaymentRefundPending,
		PaymentRefundReconciliationRequired:
		return true
	default:
		return false
	}
}

// CanTransitionTo reports whether transitioning from r.Status to next is allowed.
func (r *PaymentRefund) CanTransitionTo(next PaymentRefundStatus) bool {
	if r == nil || !next.IsValid() {
		return false
	}
	switch r.Status {
	case PaymentRefundRequested:
		return next == PaymentRefundPending ||
			next == PaymentRefundCancelled ||
			next == PaymentRefundReconciliationRequired
	case PaymentRefundPending:
		return next == PaymentRefundCompleted ||
			next == PaymentRefundFailed ||
			next == PaymentRefundReconciliationRequired
	case PaymentRefundReconciliationRequired:
		return next == PaymentRefundCompleted ||
			next == PaymentRefundFailed
	default:
		return false
	}
}

// Validate checks the core domain invariants of PaymentRefund.
func (r *PaymentRefund) Validate() error {
	if r == nil {
		return ErrInvalidID
	}
	if r.ShopID == uuid.Nil {
		return ErrInvalidShopID
	}
	if r.PaymentID == uuid.Nil {
		return ErrInvalidID
	}
	if r.AmountCents <= 0 {
		return ErrInvalidAmount
	}
	if strings.TrimSpace(r.IdempotencyKey) == "" {
		return ErrInvalidID
	}
	if !r.Status.IsValid() {
		return ErrInvalidStatus
	}
	return nil
}

package entity

import (
	"time"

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

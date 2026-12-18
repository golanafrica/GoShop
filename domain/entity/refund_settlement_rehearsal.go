package entity

import (
	"time"

	"github.com/google/uuid"
)

// RefundSettlementRehearsal is an immutable sandbox projection, not a
// settlement authorization. Signed deltas never modify real balances.
type RefundSettlementRehearsal struct {
	BatchID, RefundID, PaymentID, ShopID uuid.UUID
	Kind, ProjectedRefundState string
	WalletBalanceDeltaCents, WalletLedgerDeltaCents, WalletReservedDeltaCents int64
	EscrowLiabilityDeltaCents, RefundedPrincipalDeltaCents, ProviderCashDeltaCents int64
	CommissionDeltaCents, RetainedCommissionCents, UnusedFeeCeilingCents int64
	WalletLedgerMatchedAtRecording, WalletFrozenBefore bool
	WalletDebtBefore int64
	SandboxOnly, SettlementAllowed, RetryAllowed bool
	RecordedAt time.Time
}

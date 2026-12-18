package entity

import (
	"time"

	"github.com/google/uuid"
)

// RefundEscrowConsumptionRehearsal is historical sandbox accounting, never
// spendable escrow or a permission to settle, retry, or release funds.
type RefundEscrowConsumptionRehearsal struct {
	BatchID, RefundID, PaymentID, ShopID, EscrowID uuid.UUID
	ReversesBatchID uuid.NullUUID
	Kind, Currency, OriginalEscrowStatus, ObservedEscrowStatus string
	PrincipalCents, OriginalFeesCents, OriginalEscrowTotalCents, OriginalMerchantEntitlementCents int64
	ReleasedPrincipalBeforeCents, ReleasedPrincipalAfterCents int64
	RefundConsumedBeforeCents, RefundConsumedAfterCents, RefundConsumedDeltaCents int64
	MerchantPrincipalRemainingBeforeCents, MerchantPrincipalRemainingAfterCents int64
	EscrowLiabilityDeltaCents, WalletPrincipalDeltaCents, WalletOutgoingFeeDeltaCents int64
	WalletBalanceDeltaCents, WalletReservedDeltaCents, CustomerRefundedPrincipalDeltaCents, ProviderCashDeltaCents int64
	RetainedCommissionCents, CommissionDeltaCents int64
	CommissionReview, ProjectedEscrowState string
	SandboxOnly, SettlementAllowed, RetryAllowed, ReleaseAllowed bool
	RecordedAt time.Time
}

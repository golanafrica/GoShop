package entity

import (
	"time"

	"github.com/google/uuid"
)

// RefundCommissionReconciliation compares current local ledgers against a
// sandbox rehearsal. A local posting match is not provider cash or permission
// to recognize revenue, settle, retry or release real funds.
type RefundCommissionReconciliation struct {
	BatchID, RefundID, PaymentID, ShopID, EscrowID uuid.UUID
	ReversesBatchID uuid.NullUUID
	Kind, OriginalEscrowStatus, PaymentCommissionStatus, RecognitionStatus string
	RecordedAt, OriginalDebitRecordedAt, ReviewedAt time.Time
	RetainedCommissionCents, CommissionDeltaCents, MatchedLocalCommissionCents int64
	ProofCount, RevenueCount, ExactRevenueCount, WalletMarkerCount, ExactWalletMarkerCount int64
	PaymentClaimsCollected, SourceIdentityMatches, WalletLedgerMatches, WalletReserveMatches, PlatformLedgerMatches bool
	SandboxOnly, ManualReviewRequired, TreasuryVerified, CommissionCreditAllowed, SettlementAllowed, RetryAllowed, ReleaseAllowed bool
}

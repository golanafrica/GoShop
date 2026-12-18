package entity

import (
	"regexp"
	"time"

	"github.com/google/uuid"
)

type RefundReviewEvidenceKind string

const (
	RefundReviewMovementStatement RefundReviewEvidenceKind = "movement_statement"
	RefundReviewActualFees RefundReviewEvidenceKind = "actual_fees"
	RefundReviewCustomerCredit RefundReviewEvidenceKind = "customer_credit"
	RefundReviewExclusiveLiquidity RefundReviewEvidenceKind = "exclusive_liquidity"
	RefundReviewFinalityPolicy RefundReviewEvidenceKind = "finality_policy"
	RefundReviewSubmissionIdentity RefundReviewEvidenceKind = "submission_identity"
)

func refundReviewKinds() []RefundReviewEvidenceKind {
	return []RefundReviewEvidenceKind{
		RefundReviewMovementStatement, RefundReviewActualFees, RefundReviewCustomerCredit,
		RefundReviewExclusiveLiquidity, RefundReviewFinalityPolicy, RefundReviewSubmissionIdentity,
	}
}

var refundReviewDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validRefundReviewDigest(s string) bool {
	return refundReviewDigestPattern.MatchString(s) &&
		s != "0000000000000000000000000000000000000000000000000000000000000000"
}

func (k RefundReviewEvidenceKind) Valid() bool {
	for _, kind := range refundReviewKinds() {
		if kind == k {
			return true
		}
	}
	return false
}

// RefundReviewEvidenceSubmission only identifies an externally archived
// artifact. DeclaredCollectorID is provenance, NOT an authenticated actor or
// financial approver. No merchant-facing or admin endpoint is wired.
type RefundReviewEvidenceSubmission struct {
	Kind RefundReviewEvidenceKind
	ArchiveRef, DeclaredCollectorID uuid.UUID
	ArtifactSHA256, ExpectedSnapshotSHA256 string
	CollectedAt time.Time
}

func (s RefundReviewEvidenceSubmission) Valid() bool {
	return s.Kind.Valid() && s.ArchiveRef != uuid.Nil && s.DeclaredCollectorID != uuid.Nil &&
		validRefundReviewDigest(s.ArtifactSHA256) && validRefundReviewDigest(s.ExpectedSnapshotSHA256) &&
		!s.CollectedAt.IsZero()
}

type RefundReviewEvidenceReceipt struct {
	ID uuid.UUID
	RecordedAt time.Time
}

// RefundExternalReviewInventory is a point-in-time checklist. CurrentKinds
// means the local 094 snapshot matches, not freshness or authenticity of a
// document. Even a complete checklist grants NO authorization.
type RefundExternalReviewInventory struct {
	RefundID, PaymentID, ShopID, ClaimID uuid.UUID
	EvidenceCutoff time.Time
	SnapshotSHA256, OutcomeStatus string
	CurrentKinds []string
	TotalRecords, CurrentRecords, HistoricalRecords int64
	ManualReviewRequired, SandboxOnly bool
	EvidenceAuthenticated, ProviderTreasuryVerified, ProviderFinalityVerified bool
	ActualFeesVerified, CustomerCreditVerified, ExclusiveLiquidityVerified bool
	DispatchAllowed, SettlementAllowed, RetryAllowed, ReleaseAllowed, CommissionCreditAllowed bool
}

func (i RefundExternalReviewInventory) Safe() bool {
	if i.RefundID == uuid.Nil || i.PaymentID == uuid.Nil || i.ShopID == uuid.Nil || i.ClaimID == uuid.Nil ||
		i.EvidenceCutoff.IsZero() || !validRefundReviewDigest(i.SnapshotSHA256) ||
		i.TotalRecords < 0 || i.CurrentRecords < 0 || i.CurrentRecords > i.TotalRecords ||
		i.HistoricalRecords != i.TotalRecords-i.CurrentRecords || int64(len(i.CurrentKinds)) > i.CurrentRecords ||
		!i.ManualReviewRequired || !i.SandboxOnly || i.EvidenceAuthenticated || i.ProviderTreasuryVerified ||
		i.ProviderFinalityVerified || i.ActualFeesVerified || i.CustomerCreditVerified || i.ExclusiveLiquidityVerified ||
		i.DispatchAllowed || i.SettlementAllowed || i.RetryAllowed || i.ReleaseAllowed || i.CommissionCreditAllowed {
		return false
	}
	seen := make(map[string]bool)
	for _, kind := range i.CurrentKinds {
		if !RefundReviewEvidenceKind(kind).Valid() || seen[kind] {
			return false
		}
		seen[kind] = true
	}
	return true
}

// MissingKinds is only a document collection checklist, never an approval.
func (i RefundExternalReviewInventory) MissingKinds() []RefundReviewEvidenceKind {
	missing := make([]RefundReviewEvidenceKind, 0)
	for _, kind := range refundReviewKinds() {
		present := false
		if i.Safe() {
			for _, current := range i.CurrentKinds {
				if current == string(kind) {
					present = true
					break
				}
			}
		}
		if !present {
			missing = append(missing, kind)
		}
	}
	return missing
}

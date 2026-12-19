package entity

import (
	"time"

	"github.com/google/uuid"
)

// Scope is explicit for platform admins; SQL checks a live grant for this shop.
type RefundFinancialReviewScope struct {
	ShopID, PaymentID, RefundID, ClaimID uuid.UUID
}

func (s RefundFinancialReviewScope) Valid() bool {
	return s.ShopID != uuid.Nil && s.PaymentID != uuid.Nil && s.RefundID != uuid.Nil && s.ClaimID != uuid.Nil
}

// Actor is constructed from the authenticated request, NEVER decoded from
// the JSON body. TokenDigest is compared to the live session in PostgreSQL.
type RefundFinancialReviewActor struct {
	UserID uuid.UUID
	SessionID string
	TokenDigest string `json:"-"`
	StepUpDigest string `json:"-"`
}

func (a RefundFinancialReviewActor) Valid() bool {
	sid, err := uuid.Parse(a.SessionID)
	return a.UserID != uuid.Nil && err == nil && sid != uuid.Nil && validRefundReviewDigest(a.TokenDigest)
}

type RefundFinancialEvidenceInput struct {
	Kind RefundReviewEvidenceKind `json:"kind"`
	ArchiveRef uuid.UUID `json:"archive_ref"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	ExpectedSnapshotSHA256 string `json:"expected_snapshot_sha256"`
	CollectedAt time.Time `json:"collected_at"`
}

func (i RefundFinancialEvidenceInput) Valid() bool {
	return i.Kind.Valid() && i.ArchiveRef != uuid.Nil && validRefundReviewDigest(i.ArtifactSHA256) &&
		validRefundReviewDigest(i.ExpectedSnapshotSHA256) && !i.CollectedAt.IsZero()
}

type RefundFinancialReviewDecision struct {
	ExpectedSnapshotSHA256 string `json:"expected_snapshot_sha256"`
	Action string `json:"action"`
	ReasonCode string `json:"reason_code"`
}

func (d RefundFinancialReviewDecision) Valid() bool {
	if !validRefundReviewDigest(d.ExpectedSnapshotSHA256) {
		return false
	}
	switch d.Action {
	case "document_accepted":
		return d.ReasonCode == "document_reviewed"
	case "document_rejected":
		switch d.ReasonCode {
		case "scope_mismatch", "amount_mismatch", "insufficient_evidence", "policy_conflict", "customer_credit_unproven", "other_conflict":
			return true
		}
	}
	return false
}

type RefundFinancialReviewStatus struct {
	ShopID uuid.UUID `json:"shop_id"`
	PaymentID uuid.UUID `json:"payment_id"`
	RefundID uuid.UUID `json:"refund_id"`
	ClaimID uuid.UUID `json:"claim_id"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
	CurrentRecords int64 `json:"current_records"`
	HistoricalRecords int64 `json:"historical_records"`
	AuthenticatedIntakes int64 `json:"authenticated_intakes"`
	DoubleReviewedRecords int64 `json:"double_reviewed_records"`
	RejectedRecords int64 `json:"rejected_records"`
	DocumentaryReviewComplete bool `json:"documentary_review_complete"`
	SandboxOnly bool `json:"sandbox_only"`
	ManualReviewRequired bool `json:"manual_review_required"`
	EvidenceAuthenticated bool `json:"evidence_authenticated"`
	ProviderTreasuryVerified bool `json:"provider_treasury_verified"`
	ProviderFinalityVerified bool `json:"provider_finality_verified"`
	ActualFeesVerified bool `json:"actual_fees_verified"`
	CustomerCreditVerified bool `json:"customer_credit_verified"`
	ExclusiveLiquidityVerified bool `json:"exclusive_liquidity_verified"`
	DispatchAllowed bool `json:"dispatch_allowed"`
	SettlementAllowed bool `json:"settlement_allowed"`
	RetryAllowed bool `json:"retry_allowed"`
	ReleaseAllowed bool `json:"release_allowed"`
	CommissionCreditAllowed bool `json:"commission_credit_allowed"`
}

func (s RefundFinancialReviewStatus) Safe(scope RefundFinancialReviewScope) bool {
	return scope.Valid() && s.ShopID == scope.ShopID && s.PaymentID == scope.PaymentID &&
		s.RefundID == scope.RefundID && s.ClaimID == scope.ClaimID && validRefundReviewDigest(s.SnapshotSHA256) &&
		s.CurrentRecords >= 0 && s.HistoricalRecords >= 0 && s.AuthenticatedIntakes >= 0 &&
		s.AuthenticatedIntakes <= s.CurrentRecords && s.DoubleReviewedRecords >= 0 &&
		s.DoubleReviewedRecords <= s.AuthenticatedIntakes && s.RejectedRecords >= 0 &&
		s.RejectedRecords <= s.AuthenticatedIntakes && (!s.DocumentaryReviewComplete ||
		(s.CurrentRecords >= 6 && s.DoubleReviewedRecords == s.CurrentRecords && s.RejectedRecords == 0)) &&
		s.SandboxOnly && s.ManualReviewRequired && !s.EvidenceAuthenticated && !s.ProviderTreasuryVerified &&
		!s.ProviderFinalityVerified && !s.ActualFeesVerified && !s.CustomerCreditVerified && !s.ExclusiveLiquidityVerified &&
		!s.DispatchAllowed && !s.SettlementAllowed && !s.RetryAllowed && !s.ReleaseAllowed && !s.CommissionCreditAllowed
}

type RefundFinancialReviewDocument struct {
	EvidenceID uuid.UUID `json:"evidence_id"`
	Kind RefundReviewEvidenceKind `json:"kind"`
	ArchiveRef uuid.UUID `json:"archive_ref"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	SnapshotSHA256 string `json:"snapshot_sha256"`
	CollectedAt time.Time `json:"collected_at"`
	CurrentSnapshot bool `json:"current_snapshot"`
	AuthenticatedIntake bool `json:"authenticated_intake"`
	Acceptances int64 `json:"acceptances"`
	Rejections int64 `json:"rejections"`
	DocumentReviewed bool `json:"document_reviewed"`
}

func (d RefundFinancialReviewDocument) Safe() bool {
	return d.EvidenceID != uuid.Nil && d.ArchiveRef != uuid.Nil && d.Kind.Valid() &&
		validRefundReviewDigest(d.ArtifactSHA256) && validRefundReviewDigest(d.SnapshotSHA256) && !d.CollectedAt.IsZero() &&
		d.Acceptances >= 0 && d.Rejections >= 0 && (d.AuthenticatedIntake || (d.Acceptances == 0 && d.Rejections == 0)) &&
		d.DocumentReviewed == (d.AuthenticatedIntake && d.Acceptances >= 2 && d.Rejections == 0)
}

func (a RefundFinancialReviewActor) StepUpValid() bool {
	return a.Valid() && validRefundReviewDigest(a.StepUpDigest)
}

func ValidRefundFinancialStepUpPurpose(p string) bool {
	return p == "review" || p == "manage_grants"
}

func ValidRefundFinancialTOTPCode(c string) bool {
	if len(c) != 6 { return false }
	for _,d := range c { if d<'0' || d>'9' { return false } }
	return true
}

type RefundFinancialStepUp struct {
	Token string `json:"step_up_token"`
	Purpose string `json:"purpose"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RefundFinancialGrantInput struct {
	Capability string `json:"capability"`
	Enabled *bool `json:"enabled"`
	ExpectedRevision *int64 `json:"expected_revision"`
}

func (i RefundFinancialGrantInput) Valid() bool {
	return (i.Capability=="collector" || i.Capability=="reviewer") && i.Enabled!=nil &&
		i.ExpectedRevision!=nil && *i.ExpectedRevision>=0
}

type RefundFinancialGrantStatus struct {
	ShopID uuid.UUID `json:"shop_id"`
	UserID uuid.UUID `json:"user_id"`
	Capability string `json:"capability"`
	Enabled bool `json:"enabled"`
	Revision int64 `json:"revision"`
}

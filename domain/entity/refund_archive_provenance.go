package entity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const RefundArchiveMaxBytes = 1 << 20

// A bounded submission; the artifact is hashed in memory, never persisted.
type RefundArchiveSubmission struct {
	AttestationID uuid.UUID `json:"attestation_id"`
	KeyID uuid.UUID `json:"key_id"`
	ExpectedSnapshotSHA256 string `json:"expected_snapshot_sha256"`
	IssuedAt time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Signature []byte `json:"signature"`
	Artifact []byte `json:"artifact"`
}

func (i RefundArchiveSubmission) Valid() bool {
	return i.AttestationID!=uuid.Nil && i.KeyID!=uuid.Nil && validRefundReviewDigest(i.ExpectedSnapshotSHA256) &&
		len(i.Artifact)>0 && len(i.Artifact)<=RefundArchiveMaxBytes && len(i.Signature)==ed25519.SignatureSize &&
		validArchiveTime(i.IssuedAt,i.ExpiresAt)
}

func validArchiveTime(issued, expires time.Time) bool {
	return !issued.IsZero() && !expires.IsZero() && issued.Nanosecond()==0 && expires.Nanosecond()==0 &&
		expires.After(issued) && expires.Sub(issued)<=24*time.Hour
}

func RefundArchiveArtifactDigest(b []byte) string {
	h:=sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Every field is canonical, fixed-format and domain separated. The snapshot
// digest binds the complete local payout correlation (environment/project/id).
// This manifest is a GoShop archive custody protocol, not a PSP wire schema.
type RefundArchiveManifest struct {
	Scope RefundFinancialReviewScope
	EvidenceID,ArchiveRef,AttestationID,KeyID,CustodianRef uuid.UUID
	Kind RefundReviewEvidenceKind
	ArtifactSHA256,SnapshotSHA256 string
	IssuedAt,ExpiresAt time.Time
}

func (m RefundArchiveManifest) Canonical() ([]byte,bool) {
	if !m.Scope.Valid() || m.EvidenceID==uuid.Nil || m.ArchiveRef==uuid.Nil || m.AttestationID==uuid.Nil ||
		m.KeyID==uuid.Nil || m.CustodianRef==uuid.Nil || !m.Kind.Valid() ||
		!validRefundReviewDigest(m.ArtifactSHA256) || !validRefundReviewDigest(m.SnapshotSHA256) ||
		!validArchiveTime(m.IssuedAt,m.ExpiresAt) { return nil,false }
	return []byte(strings.Join([]string{"GoShop/refund-archive-custody/v1/sandbox",
		m.Scope.ShopID.String(),m.Scope.PaymentID.String(),m.Scope.RefundID.String(),m.Scope.ClaimID.String(),
		m.EvidenceID.String(),m.ArchiveRef.String(),m.AttestationID.String(),m.KeyID.String(),m.CustodianRef.String(),
		string(m.Kind),m.ArtifactSHA256,m.SnapshotSHA256,strconv.FormatInt(m.IssuedAt.Unix(),10),strconv.FormatInt(m.ExpiresAt.Unix(),10)},"\n")+"\n"),true
}

func (m RefundArchiveManifest) Verify(publicKey,signature []byte) bool {
	msg,ok:=m.Canonical()
	return ok && len(publicKey)==ed25519.PublicKeySize && len(signature)==ed25519.SignatureSize &&
		ed25519.Verify(ed25519.PublicKey(publicKey),msg,signature)
}

// Provenance describes custody only. Signature validity never implies the
// content is correct, the provider signed it or money may move.
type RefundArchiveProvenance struct {
	AttestationID uuid.UUID `json:"attestation_id"`
	EvidenceID uuid.UUID `json:"evidence_id"`
	KeyID uuid.UUID `json:"key_id"`
	CustodianRef uuid.UUID `json:"custodian_ref"`
	VerifiedAt time.Time `json:"verified_at"`
	ExpiresAt time.Time `json:"expires_at"`
	SignatureValid bool `json:"signature_valid"`
	CurrentSnapshot bool `json:"current_snapshot"`
	CustodianTrustCurrent bool `json:"custodian_trust_current"`
	ArchiveProvenanceCurrent bool `json:"archive_provenance_current"`
	Source string `json:"source"`
	ProviderEvidenceAuthenticated bool `json:"provider_evidence_authenticated"`
	SettlementAllowed bool `json:"settlement_allowed"`
}

func (p RefundArchiveProvenance) Safe(evidenceID uuid.UUID) bool {
	return evidenceID!=uuid.Nil && p.EvidenceID==evidenceID && p.AttestationID!=uuid.Nil && p.KeyID!=uuid.Nil &&
		p.CustodianRef!=uuid.Nil && !p.VerifiedAt.IsZero() && p.ExpiresAt.After(p.VerifiedAt) &&
		p.Source=="archive_custodian" && !p.ProviderEvidenceAuthenticated && !p.SettlementAllowed &&
		(!p.ArchiveProvenanceCurrent || (p.SignatureValid && p.CurrentSnapshot && p.CustodianTrustCurrent))
}

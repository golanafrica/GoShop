package entity

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundArchiveManifestBindsEveryField(t *testing.T) {
	pub,priv,err:=ed25519.GenerateKey(rand.Reader)
	require.NoError(t,err)
	now:=time.Now().UTC().Truncate(time.Second)
	m:=RefundArchiveManifest{Scope:RefundFinancialReviewScope{ShopID:uuid.New(),PaymentID:uuid.New(),RefundID:uuid.New(),ClaimID:uuid.New()},
		EvidenceID:uuid.New(),ArchiveRef:uuid.New(),AttestationID:uuid.New(),KeyID:uuid.New(),CustodianRef:uuid.New(),
		Kind:RefundReviewMovementStatement,ArtifactSHA256:RefundArchiveArtifactDigest([]byte("original archive bytes")),
		SnapshotSHA256:strings.Repeat("b",64),IssuedAt:now,ExpiresAt:now.Add(time.Hour)}
	canonical,ok:=m.Canonical()
	require.True(t,ok)
	require.True(t,strings.HasPrefix(string(canonical),"GoShop/refund-archive-custody/v1/sandbox\n"))
	require.Len(t,strings.Split(string(canonical),"\n"),16)
	sig:=ed25519.Sign(priv,canonical)
	require.True(t,m.Verify(pub,sig))
	for _,edit:=range []func(*RefundArchiveManifest){
		func(x *RefundArchiveManifest){x.Scope.ShopID=uuid.New()},
		func(x *RefundArchiveManifest){x.Scope.PaymentID=uuid.New()},
		func(x *RefundArchiveManifest){x.Scope.RefundID=uuid.New()},
		func(x *RefundArchiveManifest){x.Scope.ClaimID=uuid.New()},
		func(x *RefundArchiveManifest){x.EvidenceID=uuid.New()},
		func(x *RefundArchiveManifest){x.ArchiveRef=uuid.New()},
		func(x *RefundArchiveManifest){x.AttestationID=uuid.New()},
		func(x *RefundArchiveManifest){x.KeyID=uuid.New()},
		func(x *RefundArchiveManifest){x.CustodianRef=uuid.New()},
		func(x *RefundArchiveManifest){x.Kind=RefundReviewActualFees},
		func(x *RefundArchiveManifest){x.ArtifactSHA256=RefundArchiveArtifactDigest([]byte("modified archive bytes"))},
		func(x *RefundArchiveManifest){x.SnapshotSHA256=strings.Repeat("c",64)},
		func(x *RefundArchiveManifest){x.IssuedAt=x.IssuedAt.Add(time.Second)},
		func(x *RefundArchiveManifest){x.ExpiresAt=x.ExpiresAt.Add(time.Second)},
	} { x:=m; edit(&x); require.False(t,x.Verify(pub,sig)) }
	other,_,err:=ed25519.GenerateKey(rand.Reader)
	require.NoError(t,err)
	require.False(t,m.Verify(other,sig))
	require.False(t,m.Verify(pub,sig[:63]))
	x:=m
	x.IssuedAt=x.IssuedAt.In(time.FixedZone("west",-5*3600))
	x.ExpiresAt=x.ExpiresAt.In(time.FixedZone("east",3*3600))
	require.True(t,x.Verify(pub,sig))
	x.IssuedAt=x.IssuedAt.Add(time.Nanosecond)
	require.False(t,x.Verify(pub,sig))
	i:=RefundArchiveSubmission{AttestationID:m.AttestationID,KeyID:m.KeyID,ExpectedSnapshotSHA256:m.SnapshotSHA256,
		IssuedAt:m.IssuedAt,ExpiresAt:m.ExpiresAt,Signature:sig,Artifact:[]byte("original archive bytes")}
	require.True(t,i.Valid())
	i.Artifact=make([]byte,RefundArchiveMaxBytes+1)
	require.False(t,i.Valid())
}

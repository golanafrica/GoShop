package payment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type registryPayinReaderFunc func(context.Context, entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error)

func (f registryPayinReaderFunc) VerifyPayin(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
	return f(ctx, x)
}

func TestRefundEvidenceRegistry_ExactRoutesAndNoOrangeFallback(t *testing.T) {
	ctx := context.Background()
	x := refundPayinTestExpectation()
	var calls1, calls2 atomic.Int32
	first := newRefundPayinTestReader(t, func(w http.ResponseWriter, r *http.Request) {
		calls1.Add(1)
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(refundPayinTestFields(x))
	})
	second := newRefundPayinTestReader(t, func(w http.ResponseWriter, r *http.Request) {
		calls2.Add(1)
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		fields := refundPayinTestFields(x)
		fields["transId"] = "YP-other-reader"
		_ = json.NewEncoder(w).Encode(fields)
	})
	secondScope := x.Identity.Scope
	secondScope.ProjectID = "another-payout"
	a, err := NewYengaRefundEvidenceBinding(x.Identity.Scope, first, nil)
	require.NoError(t, err)
	b, err := NewYengaRefundEvidenceBinding(secondScope, second, nil)
	require.NoError(t, err)
	reg, err := NewRefundEvidenceRegistry(a, b)
	require.NoError(t, err)
	caps, err := reg.Capabilities(a.Route)
	require.NoError(t, err)
	require.True(t, caps.OriginalPayin)
	require.False(t, caps.IndicativeFunding || caps.PayoutOutcome || caps.ProviderGuarantees ||
		caps.TreasuryMovement || caps.TreasuryStatement || caps.DispatchAllowed || caps.SettlementAllowed || caps.RetryAllowed)

	// ORANGE_MONEY in the method is not ProviderOrangeMoney.
	foreign := a.Route
	foreign.Provider = entity.ProviderOrangeMoney
	_, err = reg.Capabilities(foreign)
	require.ErrorIs(t, err, ErrRefundEvidenceRouteUnavailable)
	foreign = a.Route
	foreign.Protocol = "unqualified-orange-or-other"
	_, err = reg.Capabilities(foreign)
	require.ErrorIs(t, err, ErrRefundEvidenceRouteUnavailable)

	router := reg.LegacyYengaReader()
	for _, changed := range []func(*entity.RefundPayinExpectation){
		func(v *entity.RefundPayinExpectation) { v.Identity.Scope.OrganizationID = "foreign-org" },
		func(v *entity.RefundPayinExpectation) { v.Identity.Scope.ProjectID = "missing-payout" },
		func(v *entity.RefundPayinExpectation) { v.Identity.Scope.Environment = "production" },
		func(v *entity.RefundPayinExpectation) { v.Identity.Scope.PaymentMethod = "MOOV_MONEY" },
		func(v *entity.RefundPayinExpectation) { v.Identity.Currency = entity.CurrencyXAF },
	} {
		other := x
		changed(&other)
		got, err := router.VerifyPayin(ctx, other)
		require.Error(t, err)
		require.Nil(t, got)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = router.VerifyPayin(cancelled, x)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, calls1.Load())
	require.Zero(t, calls2.Load())

	got, err := router.VerifyPayin(ctx, x)
	require.NoError(t, err)
	require.Equal(t, "YP-test-1", got.TransactionID)
	other := x
	other.Identity.Scope = secondScope
	got, err = router.VerifyPayin(ctx, other)
	require.NoError(t, err)
	require.Equal(t, "YP-other-reader", got.TransactionID)
	require.EqualValues(t, 1, calls1.Load())
	require.EqualValues(t, 1, calls2.Load())
}

func TestRefundEvidenceRegistry_RejectsInvalidRegistrationAndWrongPayinProject(t *testing.T) {
	x := refundPayinTestExpectation()
	r, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
		APIKey: "test-read-key", OrganizationID: "test-org", ProjectID: "test-payin", Environment: "sandbox",
	})
	require.NoError(t, err)
	b, err := NewYengaRefundEvidenceBinding(x.Identity.Scope, r, nil)
	require.NoError(t, err)
	_, err = NewRefundEvidenceRegistry(b,b)
	require.ErrorIs(t, err, ErrRefundEvidenceBindingInvalid)
	for _, change := range []func(*RefundEvidenceBinding){
		func(v *RefundEvidenceBinding) { v.Route.Provider = entity.ProviderOrangeMoney },
		func(v *RefundEvidenceBinding) { v.Route.Protocol = "future" },
		func(v *RefundEvidenceBinding) { v.Route.Scope.PaymentMethod = "UNKNOWN" },
		func(v *RefundEvidenceBinding) { v.Route.Currency = entity.CurrencyXAF },
		func(v *RefundEvidenceBinding) { v.PayinProjectID = v.Route.Scope.ProjectID },
		func(v *RefundEvidenceBinding) { v.OriginalPayin = nil },
		func(v *RefundEvidenceBinding) { var typedNil *YengaRefundPayinReader; v.OriginalPayin = typedNil },
	} {
		bad := b
		change(&bad)
		_, err := NewRefundEvidenceRegistry(bad)
		require.ErrorIs(t, err, ErrRefundEvidenceBindingInvalid)
	}
	foreign := x.Identity.Scope
	foreign.Environment = "production"
	_, err = NewYengaRefundEvidenceBinding(foreign, r,nil)
	require.ErrorIs(t, err, ErrRefundEvidenceBindingInvalid)
	foreign = x.Identity.Scope
	foreign.OrganizationID = "foreign"
	_, err = NewYengaRefundEvidenceBinding(foreign,r,nil)
	require.ErrorIs(t, err, ErrRefundEvidenceBindingInvalid)

	// The local pay-in expectation permits a project distinct from payout;
	// the bridge additionally requires the exact configured pay-in project.
	b.OriginalPayin = registryPayinReaderFunc(func(context.Context, entity.RefundPayinExpectation) (*entity.RefundPayinEvidence,error) {
		return &entity.RefundPayinEvidence{PayinProjectID:"incorrect-payin"},nil
	})
	reg, err := NewRefundEvidenceRegistry(b)
	require.NoError(t,err)
	_, err = reg.LegacyYengaReader().VerifyPayin(context.Background(),x)
	require.ErrorIs(t,err,repository.ErrRefundPayinEvidenceReview)
}

func TestRefundEvidenceRegistry_IndicativeFundingDoesNotGrantOtherCapabilities(t *testing.T) {
	ctx := context.Background()
	x := refundFundingSnapshot()
	payin, err := NewYengaRefundPayinReader(YengaRefundPayinReadConfig{
		APIKey: "test-pay-in", OrganizationID: "group_42", ProjectID: "payin", Environment: "sandbox",
	})
	require.NoError(t, err)
	payout := newPayoutReaderForTest(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch req.URL.Path {
		case "/groups/group_42/project/project_42/payout/configs":
			_, _ = w.Write([]byte(indicativeConfigFixture))
		case "/groups/group_42/project/project_42/payout/stats":
			_, _ = w.Write([]byte(indicativeStatsFixture))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	payout.baseURL = srv.URL
	b, err := NewYengaRefundEvidenceBinding(x.Identity.Scope,payin,payout)
	require.NoError(t,err)
	reg, err := NewRefundEvidenceRegistry(b)
	require.NoError(t,err)
	caps, err := reg.Capabilities(b.Route)
	require.NoError(t,err)
	require.True(t,caps.OriginalPayin && caps.IndicativeFunding)
	require.False(t,caps.ProviderGuarantees || caps.PayoutOutcome || caps.TreasuryMovement || caps.TreasuryStatement ||
		caps.DispatchAllowed || caps.SettlementAllowed || caps.RetryAllowed)
	reader := reg.LegacyYengaReader()
	other := x
	other.PayinProjectID = "another-payin"
	_,err = reader.ReadRefundPayoutIndicativeFunding(ctx,other)
	require.ErrorIs(t,err,repository.ErrRefundPayoutPreflightReview)
	_,err = reader.ReadRefundPayoutGuarantees(ctx,x)
	require.ErrorIs(t,err,ErrRefundEvidenceCapabilityUnavailable)
	outcome := entity.RefundPayoutOutcomeExpectation{
		RefundID:x.Identity.RefundID, PaymentID:x.Identity.PaymentID, ShopID:x.Identity.ShopID, ClaimID:uuid.New(),
		Scope:x.Identity.Scope, Currency:x.Identity.Currency, LocalReference:x.Identity.LocalReference,
		Destination:x.Identity.DestNumber, PrincipalCents:x.Identity.AmountCents, GuaranteedFeeCeilingCents:200,
		SubmissionStartedAt:time.Now().UTC().Add(-time.Minute), ProviderPayoutID:"YPPO-fixture",
	}
	_,err = reader.ReadRefundPayoutOutcome(ctx,outcome)
	require.ErrorIs(t,err,ErrRefundEvidenceCapabilityUnavailable)
	q:=entity.RefundTreasuryStatementQuery{Scope:outcome.Scope,ProviderPayoutID:outcome.ProviderPayoutID,
		LocalReference:outcome.LocalReference,Currency:outcome.Currency,SubmissionStartedAt:outcome.SubmissionStartedAt,RequiredThrough:time.Now().UTC()}
	_,err=reader.ReadRefundTreasuryStatement(ctx,q)
	require.ErrorIs(t,err,ErrRefundEvidenceCapabilityUnavailable)
	require.Zero(t,calls.Load())
	got,err:=reader.ReadRefundPayoutIndicativeFunding(ctx,x)
	require.NoError(t,err)
	require.EqualValues(t,50200,got.ProjectBalanceCents)
	require.EqualValues(t,2,calls.Load())
	diagnostic,ok:=x.InspectIndicativeFunding(got,time.Now().UTC())
	require.True(t,ok)
	require.False(t,diagnostic.ProviderGuaranteesVerified || diagnostic.DispatchAllowed || diagnostic.SettlementAllowed)

	// Wrong payout config, or a production registration of payout evidence,
	// is rejected before any network access.
	wrong:=x.Identity.Scope
	wrong.ProjectID="other-payout"
	_,err=NewYengaRefundEvidenceBinding(wrong,payin,payout)
	require.ErrorIs(t,err,ErrRefundEvidenceBindingInvalid)
	b.Route.Scope.Environment="production"
	_,err=NewRefundEvidenceRegistry(b)
	require.ErrorIs(t,err,ErrRefundEvidenceBindingInvalid)
	require.EqualValues(t,2,calls.Load())
}

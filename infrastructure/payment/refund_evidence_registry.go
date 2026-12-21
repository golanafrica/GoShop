package payment

import (
	"context"
	"errors"
	"reflect"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
)

var (
	ErrRefundEvidenceRouteUnavailable = errors.New("refund evidence route unavailable")
	ErrRefundEvidenceCapabilityUnavailable = errors.New("refund evidence capability unavailable")
	ErrRefundEvidenceBindingInvalid = errors.New("invalid or duplicate refund evidence binding")
)

// RefundEvidenceBinding is constructed only by trusted composition code.
// Capabilities are independent: a point-in-time balance or an ordinary PSP
// CheckStatus can never become a guarantee, payout binding or treasury proof.
// All types below are the existing Yenga v1 local evidence protocol; another
// protocol needs its own validators/bridge and durable identity first.
type RefundEvidenceBinding struct {
	Route             entity.RefundEvidenceRoute
	PayinProjectID    string
	OriginalPayin     repository.RefundPayinEvidenceReader
	IndicativeFunding repository.RefundPayoutIndicativeFundingReader
	PayoutOutcome     repository.RefundPayoutOutcomeReader
	ProviderGuarantees repository.RefundPayoutGuaranteeReader
	TreasuryMovement   repository.RefundShadowTreasuryReader
	TreasuryStatement  repository.RefundTreasuryStatementReader
}

// RefundEvidenceRegistry is separate from the generic payment Registry.
// Immutable after construction, exact route only, no fallback/cross-PSP
// selection, no ordinary Provider, no submit/retry/refund method.
type RefundEvidenceRegistry struct {
	bindings map[entity.RefundEvidenceRoute]RefundEvidenceBinding
}

func NewRefundEvidenceRegistry(bindings ...RefundEvidenceBinding) (*RefundEvidenceRegistry, error) {
	r := &RefundEvidenceRegistry{bindings: make(map[entity.RefundEvidenceRoute]RefundEvidenceBinding, len(bindings))}
	for _, b := range bindings {
		if !validRefundEvidenceBinding(b) {
			return nil, ErrRefundEvidenceBindingInvalid
		}
		if _, exists := r.bindings[b.Route]; exists {
			return nil, ErrRefundEvidenceBindingInvalid
		}
		r.bindings[b.Route] = b
	}
	return r, nil
}

func validRefundEvidenceBinding(b RefundEvidenceBinding) bool {
	// Never reinterpret existing Yenga-specific tables/observations as
	// Orange direct or another protocol. No default profile.
	if b.Route.Provider != entity.ProviderYengaPay || b.Route.Protocol != entity.RefundEvidenceProtocolYengaV1 ||
		b.Route.Currency != entity.CurrencyXOF || b.Route.Scope.Validate() != nil ||
		!refundPayinScope.MatchString(b.PayinProjectID) || b.PayinProjectID == b.Route.Scope.ProjectID {
		return false
	}
	method, ok := entity.RefundPayinPayoutMethod(b.Route.Scope.PaymentMethod)
	if !ok || method != b.Route.Scope.PaymentMethod {
		return false
	}
	configured := false
	for _, v := range []interface{}{b.OriginalPayin, b.IndicativeFunding, b.PayoutOutcome, b.ProviderGuarantees, b.TreasuryMovement, b.TreasuryStatement} {
		if v == nil {
			continue
		}
		// An interface containing a typed nil is not a usable capability.
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
			if rv.IsNil() {
				return false
			}
		}
		configured = true
	}
	if !configured {
		return false
	}
	// Pay-in reading has an existing explicit production reader; the
	// refund payout/treasury evidence protocol is still sandbox-only.
	if b.Route.Scope.Environment != "sandbox" &&
		(b.IndicativeFunding != nil || b.PayoutOutcome != nil || b.ProviderGuarantees != nil ||
			b.TreasuryMovement != nil || b.TreasuryStatement != nil) {
		return false
	}
	return true
}

// Capabilities reports only installed read interfaces for the exact route.
// It cannot report dispatch, settlement or retry permission.
func (r *RefundEvidenceRegistry) Capabilities(route entity.RefundEvidenceRoute) (entity.RefundEvidenceCapabilities, error) {
	b, err := r.binding(route)
	if err != nil {
		return entity.RefundEvidenceCapabilities{}, err
	}
	return entity.RefundEvidenceCapabilities{
		OriginalPayin: b.OriginalPayin != nil, IndicativeFunding: b.IndicativeFunding != nil,
		PayoutOutcome: b.PayoutOutcome != nil, ProviderGuarantees: b.ProviderGuarantees != nil,
		TreasuryMovement: b.TreasuryMovement != nil, TreasuryStatement: b.TreasuryStatement != nil,
	}, nil
}

func (r *RefundEvidenceRegistry) binding(route entity.RefundEvidenceRoute) (RefundEvidenceBinding, error) {
	if r != nil {
		if b, ok := r.bindings[route]; ok {
			return b, nil
		}
	}
	return RefundEvidenceBinding{}, ErrRefundEvidenceRouteUnavailable
}

// NewYengaRefundEvidenceBinding wires only the already implemented strict
// readers. The PAYOUT detail reader does NOT establish a refund outcome
// binding; no guarantee or treasury interface is manufactured here.
func NewYengaRefundEvidenceBinding(scope entity.RefundPayoutScope, payin *YengaRefundPayinReader, payout *YengaPayoutReader) (RefundEvidenceBinding, error) {
	if payin == nil || payin.cfg.OrganizationID != scope.OrganizationID || payin.cfg.Environment != scope.Environment ||
		payin.cfg.ProjectID == scope.ProjectID {
		return RefundEvidenceBinding{}, ErrRefundEvidenceBindingInvalid
	}
	b := RefundEvidenceBinding{
		Route: entity.LegacyYengaRefundEvidenceRoute(scope, entity.CurrencyXOF),
		PayinProjectID: payin.cfg.ProjectID, OriginalPayin: payin,
	}
	if payout != nil {
		if payout.config.OrganizationID != scope.OrganizationID || payout.config.ProjectID != scope.ProjectID ||
			payout.config.Environment != scope.Environment {
			return RefundEvidenceBinding{}, ErrRefundEvidenceBindingInvalid
		}
		b.IndicativeFunding = payout
	}
	if !validRefundEvidenceBinding(b) {
		return RefundEvidenceBinding{}, ErrRefundEvidenceBindingInvalid
	}
	return b, nil
}

// LegacyYengaReader bridges the scope on the existing durable 082-094
// expectations to a versioned route. Its PSP is explicit, never derived
// from the operator string or the normal payment registry. The use cases
// must still independently validate and transactionally capture evidence.
func (r *RefundEvidenceRegistry) LegacyYengaReader() *LegacyYengaRefundEvidenceReader {
	return &LegacyYengaRefundEvidenceReader{registry: r}
}

type LegacyYengaRefundEvidenceReader struct {
	registry *RefundEvidenceRegistry
}

var (
	_ repository.RefundPayinEvidenceReader = (*LegacyYengaRefundEvidenceReader)(nil)
	_ repository.RefundPayoutIndicativeFundingReader = (*LegacyYengaRefundEvidenceReader)(nil)
	_ repository.RefundPayoutOutcomeReader = (*LegacyYengaRefundEvidenceReader)(nil)
	_ repository.RefundPayoutGuaranteeReader = (*LegacyYengaRefundEvidenceReader)(nil)
	_ repository.RefundShadowTreasuryReader = (*LegacyYengaRefundEvidenceReader)(nil)
	_ repository.RefundTreasuryStatementReader = (*LegacyYengaRefundEvidenceReader)(nil)
)

func (r *LegacyYengaRefundEvidenceReader) binding(ctx context.Context, scope entity.RefundPayoutScope, currency entity.Currency) (RefundEvidenceBinding, error) {
	if err := ctx.Err(); err != nil {
		return RefundEvidenceBinding{}, err
	}
	if r == nil {
		return RefundEvidenceBinding{}, ErrRefundEvidenceRouteUnavailable
	}
	return r.registry.binding(entity.LegacyYengaRefundEvidenceRoute(scope, currency))
}

func (r *LegacyYengaRefundEvidenceReader) VerifyPayin(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
	method, ok := entity.RefundPayinPayoutMethod(x.Identity.PayinSource)
	if x.Validate() != nil || !ok || method != x.Identity.Scope.PaymentMethod {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	b, err := r.binding(ctx, x.Identity.Scope, x.Identity.Currency)
	if err != nil {
		return nil, err
	}
	if b.OriginalPayin == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	got, err := b.OriginalPayin.VerifyPayin(ctx, x)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Bind the read to the explicitly configured original pay-in project,
	// not merely any project different from the payout project.
	if got == nil || got.PayinProjectID != b.PayinProjectID {
		return nil, repository.ErrRefundPayinEvidenceReview
	}
	return got, nil
}

func (r *LegacyYengaRefundEvidenceReader) preflightBinding(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (RefundEvidenceBinding, error) {
	if !x.Valid(time.Now().UTC()) || x.Identity.Scope.Environment != "sandbox" {
		return RefundEvidenceBinding{}, repository.ErrRefundPayoutPreflightReview
	}
	b, err := r.binding(ctx, x.Identity.Scope, x.Identity.Currency)
	if err != nil {
		return RefundEvidenceBinding{}, err
	}
	if x.PayinProjectID != b.PayinProjectID {
		return RefundEvidenceBinding{}, repository.ErrRefundPayoutPreflightReview
	}
	return b, nil
}

func (r *LegacyYengaRefundEvidenceReader) ReadRefundPayoutIndicativeFunding(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
	b, err := r.preflightBinding(ctx, x)
	if err != nil {
		return nil, err
	}
	if b.IndicativeFunding == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	return b.IndicativeFunding.ReadRefundPayoutIndicativeFunding(ctx, x)
}

func (r *LegacyYengaRefundEvidenceReader) ReadRefundPayoutGuarantees(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
	b, err := r.preflightBinding(ctx, x)
	if err != nil {
		return nil, err
	}
	if b.ProviderGuarantees == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	return b.ProviderGuarantees.ReadRefundPayoutGuarantees(ctx, x)
}

func (r *LegacyYengaRefundEvidenceReader) ReadRefundPayoutOutcome(ctx context.Context, x entity.RefundPayoutOutcomeExpectation) (*entity.RefundPayoutOutcomeObservation, error) {
	if !x.Valid() {
		return nil, repository.ErrRefundPayoutOutcomeReview
	}
	b, err := r.binding(ctx, x.Scope, x.Currency)
	if err != nil {
		return nil, err
	}
	if b.PayoutOutcome == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	return b.PayoutOutcome.ReadRefundPayoutOutcome(ctx, x)
}

func (r *LegacyYengaRefundEvidenceReader) ReadRefundShadowTreasuryMovement(ctx context.Context, x entity.RefundShadowJournalExpectation) (*entity.RefundShadowTreasuryEvidence, error) {
	if !x.Valid() {
		return nil, repository.ErrRefundShadowJournalReview
	}
	b, err := r.binding(ctx, x.Scope, x.Currency)
	if err != nil {
		return nil, err
	}
	if b.TreasuryMovement == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	return b.TreasuryMovement.ReadRefundShadowTreasuryMovement(ctx, x)
}

func (r *LegacyYengaRefundEvidenceReader) ReadRefundTreasuryStatement(ctx context.Context, q entity.RefundTreasuryStatementQuery) (*entity.RefundTreasuryStatement, error) {
	if q.Scope.Environment != "sandbox" || q.Scope.Validate() != nil || q.Currency != entity.CurrencyXOF ||
		!yengaPayoutID.MatchString(q.ProviderPayoutID) || q.LocalReference == "" || q.SubmissionStartedAt.IsZero() ||
		q.RequiredThrough.Before(q.SubmissionStartedAt) {
		return nil, repository.ErrRefundTreasuryReadinessReview
	}
	b, err := r.binding(ctx, q.Scope, q.Currency)
	if err != nil {
		return nil, err
	}
	if b.TreasuryStatement == nil {
		return nil, ErrRefundEvidenceCapabilityUnavailable
	}
	return b.TreasuryStatement.ReadRefundTreasuryStatement(ctx, q)
}

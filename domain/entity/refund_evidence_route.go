package entity

// RefundEvidenceProtocol identifies a versioned local evidence contract,
// not a provider API version or proof of qualification. The current 082-094
// persistent model is YengaPay-specific (including its provider references).
type RefundEvidenceProtocol string

const RefundEvidenceProtocolYengaV1 RefundEvidenceProtocol = "yenga_refund_evidence_v1"

// RefundEvidenceRoute is an internal, exact routing key. Provider identifies
// the PSP, NOT its payment method. Scope identifiers are local configuration
// bindings, not credentials or arbitrary URLs. Other providers require
// explicit protocol support and a durable provider-bound identity first.
type RefundEvidenceRoute struct {
	Provider PaymentProvider
	Protocol RefundEvidenceProtocol
	Scope    RefundPayoutScope
	Currency Currency
}

// LegacyYengaRefundEvidenceRoute is deliberately explicit: an ORANGE_MONEY
// method inside the legacy YengaPay protocol is never a direct Orange PSP.
func LegacyYengaRefundEvidenceRoute(scope RefundPayoutScope, currency Currency) RefundEvidenceRoute {
	return RefundEvidenceRoute{Provider: ProviderYengaPay, Protocol: RefundEvidenceProtocolYengaV1, Scope: scope, Currency: currency}
}

// RefundEvidenceCapabilities is a diagnostic of configured read interfaces,
// not evidence, contractual qualification, exclusive liquidity or permission.
type RefundEvidenceCapabilities struct {
	OriginalPayin, IndicativeFunding, PayoutOutcome bool
	ProviderGuarantees, TreasuryMovement, TreasuryStatement bool
	DispatchAllowed, SettlementAllowed, RetryAllowed bool
}

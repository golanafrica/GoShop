package payment

import (
	"context"
	"errors"

	"Goshop/domain/entity"
)

// ErrOrangeMoneyBFUnqualified is a local activation error, not a provider
// rejection, authentication failure, or remote transaction result.
var ErrOrangeMoneyBFUnqualified = errors.New("direct Orange Money Burkina Faso contract is not qualified")

// OrangeMoneyBFDirectProvider is the disabled boundary for a future direct
// integration. A provider code is not a capability. There is intentionally
// no credential, URL, HTTP client, endpoint, status mapping, or fake success.
// Runtime composition must not register this placeholder. Even accidental
// registration or direct invocation cannot perform a provider operation.
type OrangeMoneyBFDirectProvider struct{}

var _ Provider = (*OrangeMoneyBFDirectProvider)(nil)

func (*OrangeMoneyBFDirectProvider) Code() entity.PaymentProvider {
	return entity.ProviderOrangeMoney
}

func (*OrangeMoneyBFDirectProvider) IsAvailable(context.Context) bool {
	return false
}

func (*OrangeMoneyBFDirectProvider) InitiatePayment(context.Context, *PaymentRequest) (*PaymentResponse, error) {
	return nil, errors.Join(ErrProviderUnavailable, ErrOrangeMoneyBFUnqualified)
}

func (*OrangeMoneyBFDirectProvider) CheckStatus(context.Context, string) (*PaymentStatus, error) {
	return nil, errors.Join(ErrProviderUnavailable, ErrOrangeMoneyBFUnqualified)
}

func (*OrangeMoneyBFDirectProvider) ValidateWebhook(context.Context, []byte, string) (*WebhookEvent, error) {
	return nil, errors.Join(ErrInvalidWebhook, ErrOrangeMoneyBFUnqualified)
}

func (*OrangeMoneyBFDirectProvider) Refund(context.Context, string, int64, string, string) error {
	// No submission is possible on this disabled implementation.
	return errors.Join(&ErrRefundDefinitive{Message: "direct Orange Money refund not submitted"}, ErrOrangeMoneyBFUnqualified)
}

package payment

import (
	"context"
	"testing"

	"Goshop/domain/entity"

	"github.com/stretchr/testify/require"
)

func TestOrangeMoneyBFDirectProvider_AlwaysFailsClosed(t *testing.T) {
	ctx := context.Background()
	provider := &OrangeMoneyBFDirectProvider{}
	require.Equal(t, entity.ProviderOrangeMoney, provider.Code())
	require.False(t, provider.IsAvailable(ctx))

	resp, err := provider.InitiatePayment(ctx, &PaymentRequest{
		PaymentID: "test-id", AmountCents: 100000,
		Currency: entity.CurrencyXOF, PhoneNumber: "+22671234567",
	})
	require.Nil(t, resp)
	require.ErrorIs(t, err, ErrOrangeMoneyBFUnqualified)
	require.ErrorIs(t, err, ErrProviderUnavailable)
	status, err := provider.CheckStatus(ctx, "YP-test-existing")
	require.Nil(t, status)
	require.ErrorIs(t, err, ErrOrangeMoneyBFUnqualified)
	event, err := provider.ValidateWebhook(ctx, []byte(`{"status":"SUCCESS"}`), "fixture")
	require.Nil(t, event)
	require.ErrorIs(t, err, ErrInvalidWebhook)
	err = provider.Refund(ctx, "YP-test-existing", 100000, "+22671234567", "ORANGE_MONEY")
	require.ErrorIs(t, err, ErrOrangeMoneyBFUnqualified)
	var definitive *ErrRefundDefinitive
	require.ErrorAs(t, err, &definitive)
	require.Zero(t, definitive.HTTPStatus)

	// Even an accidentally registered placeholder cannot be selected for
	// payment initiation, and it never exposes the Yenga completion contract.
	reg := NewRegistry()
	require.NoError(t, reg.Register(provider))
	_, err = reg.GetAvailable(ctx, entity.ProviderOrangeMoney)
	require.Error(t, err)
	require.Empty(t, reg.ListAvailable(ctx))
	_, completes := interface{}(provider).(ProviderCompletable)
	require.False(t, completes)
}

func TestOrangeMoneyBFDirectProvider_NeverQualifiesLegacyEvidence(t *testing.T) {
	reg, err := NewRefundEvidenceRegistry()
	require.NoError(t, err)
	route := entity.LegacyYengaRefundEvidenceRoute(entity.RefundPayoutScope{
		Environment: "sandbox", OrganizationID: "test-org",
		ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY",
	}, entity.CurrencyXOF)
	route.Provider = entity.ProviderOrangeMoney
	_, err = reg.Capabilities(route)
	require.ErrorIs(t, err, ErrRefundEvidenceRouteUnavailable)
}

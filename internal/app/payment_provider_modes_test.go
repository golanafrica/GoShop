package app

import (
	"context"
	"testing"

	"Goshop/domain/entity"
	paymentinfra "Goshop/infrastructure/payment"
	"Goshop/infrastructure/payment/mock"

	"github.com/stretchr/testify/require"
)

func TestPaymentProviderModes_FailClosedBeforeMockRegistration(t *testing.T) {
	tests := []struct {
		name, env, mode string
		orange, moov    bool
		wantErr         error
	}{
		{"development defaults", "development", "", true, true, nil},
		{"test defaults", "test", "", true, true, nil},
		{"explicit dev mock", "dev", "mock", true, true, nil},
		{"disable Orange only", "test", "disabled", false, true, nil},
		{"production", "production", "", false, false, nil},
		{"prod alias", "prod", "", false, false, nil},
		{"production normalized", " PRODUCTION ", "", false, false, nil},
		{"prod explicit mock", "prod", "mock", false, false, errMockPaymentEnvironment},
		{"missing environment", "", "", false, false, nil},
		{"sandbox not simulation", "sandbox", "", false, false, nil},
		{"unknown environment", "produciton", "", false, false, nil},
		{"staging", "staging", "", false, false, nil},
		{"staging explicit mock", "staging", "mock", false, false, errMockPaymentEnvironment},
		{"direct in test", "test", "direct", false, false, paymentinfra.ErrOrangeMoneyBFUnqualified},
		{"direct in production", "production", "direct", false, false, paymentinfra.ErrOrangeMoneyBFUnqualified},
		{"direct in blank env", "", "direct", false, false, paymentinfra.ErrOrangeMoneyBFUnqualified},
		{"mode typo", "test", "direkt", false, false, errInvalidOrangeMoneyMode},
		{"mode typo outside dev", "prod", "auto", false, false, errInvalidOrangeMoneyMode},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reg := paymentinfra.NewRegistry()
			// The existing real Yenga provider is independent of this mode.
			// Its constructor is local; no actual request is issued here.
			yenga, err := paymentinfra.NewYengaPayProvider(paymentinfra.YengaPayConfig{
				APIKey: "test-fixture", OrganizationID: "test-org",
				ProjectID: "test-project", Env: "test",
			})
			require.NoError(t, err)
			require.NoError(t, reg.Register(yenga))
			plan, err := registerDevelopmentPaymentProviders(reg, tc.env, tc.mode)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.orange, plan.orangeMock)
			require.Equal(t, tc.moov, plan.moovMock)
			require.Equal(t, tc.orange, reg.Has(entity.ProviderOrangeMoney))
			require.Equal(t, tc.moov, reg.Has(entity.ProviderMoovMoney))
			original, err := reg.Get(entity.ProviderYengaPay)
			require.NoError(t, err)
			require.Same(t, yenga, original)

			orange, err := reg.GetAvailable(context.Background(), entity.ProviderOrangeMoney)
			if tc.orange {
				require.NoError(t, err)
				require.IsType(t, &mock.OrangeMoneyProvider{}, orange)
			} else {
				require.Error(t, err)
				require.Nil(t, orange)
			}
		})
	}
}

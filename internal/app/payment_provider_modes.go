package app

import (
	"errors"
	"strings"

	paymentinfra "Goshop/infrastructure/payment"
	"Goshop/infrastructure/payment/mock"
)

// The default is deliberately based on an allowlist, not "not production".
// Staging, sandbox, missing or unknown APP_ENV must not simulate money.
var (
	errMockPaymentEnvironment = errors.New("mock payment providers require an explicit development, dev or test environment")
	errInvalidOrangeMoneyMode = errors.New("invalid ORANGE_MONEY_MODE (expected disabled, mock or direct)")
)

type paymentSimulationPlan struct {
	orangeMock bool
	moovMock   bool
}

func resolvePaymentSimulationPlan(appEnv, orangeMode string) (paymentSimulationPlan, error) {
	env := strings.ToLower(strings.TrimSpace(appEnv))
	allowed := env == "development" || env == "dev" || env == "test"
	switch strings.ToLower(strings.TrimSpace(orangeMode)) {
	case "":
		return paymentSimulationPlan{orangeMock: allowed, moovMock: allowed}, nil
	case "mock":
		if !allowed {
			return paymentSimulationPlan{}, errMockPaymentEnvironment
		}
		return paymentSimulationPlan{orangeMock: true, moovMock: true}, nil
	case "disabled":
		return paymentSimulationPlan{moovMock: allowed}, nil
	case "direct":
		// Do not silently replace a requested direct PSP with an auto-success
		// simulator, even in a test environment.
		return paymentSimulationPlan{}, paymentinfra.ErrOrangeMoneyBFUnqualified
	default:
		return paymentSimulationPlan{}, errInvalidOrangeMoneyMode
	}
}

// Resolve policy before touching the registry. Errors stop application startup,
// so an invalid explicit configuration cannot partially enable simulators.
func registerDevelopmentPaymentProviders(registry *paymentinfra.Registry, appEnv, orangeMode string) (paymentSimulationPlan, error) {
	plan, err := resolvePaymentSimulationPlan(appEnv, orangeMode)
	if err != nil {
		return paymentSimulationPlan{}, err
	}
	if plan.orangeMock {
		if err := registry.Register(mock.NewOrangeMoneyProvider(mock.DefaultOrangeMoneyConfig())); err != nil {
			return paymentSimulationPlan{}, err
		}
	}
	if plan.moovMock {
		if err := registry.Register(mock.NewMoovMoneyProvider(mock.DefaultMoovMoneyConfig())); err != nil {
			return paymentSimulationPlan{}, err
		}
	}
	return plan, nil
}

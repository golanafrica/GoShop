package paymentusecase

import (
	"context"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/repository"
)

type legacyRefundSimulation struct {
	*RefundPaymentUsecase
}

func (uc *legacyRefundSimulation) Execute(ctx context.Context, req *paymentdto.RefundPaymentRequest) (*paymentdto.PaymentResponse, error) {
	return uc.executeLegacyRefund(ctx, req)
}

// NewLegacyRefundSimulationForTest is compiled only by go test. Existing
// mock-only reversal tests are preserved while the live Execute method always
// records an unsubmitted intent.
func NewLegacyRefundSimulationForTest(repo repository.PaymentRepository, registry PaymentRegistry, txManager repository.TxManager) *legacyRefundSimulation {
	return &legacyRefundSimulation{NewRefundPaymentUsecase(repo, registry, txManager)}
}

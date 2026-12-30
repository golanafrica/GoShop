package paymentusecase_test

import (
	"context"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCheckPaymentStatus_ReconcilesCommissionMarkersWhenEscrowAlreadyExists(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockCommissionRateRepo := mockrepo.NewMockCommissionRateRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		mockEscrowRepo,
		mockCommissionRateRepo,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	processingPayment := createProcessingPayment(shop.ID, 50000)
	processingPayment.CommissionStatus = entity.CommissionStatusPending
	processingPayment.Metadata = map[string]interface{}{
		"escrow_pending": true,
	}

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentStatus{
			ProviderRef: "TXN-123",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 50000,
		}, nil)

	mockOrderRepo.EXPECT().
		UpdateStatus(gomock.Any(), processingPayment.OrderID, string(entity.OrderStatusConfirmed)).
		Return(nil)

	mockEscrowRepo.EXPECT().
		FindByOrderID(gomock.Any(), processingPayment.OrderID.String()).
		Return(&entity.EscrowAccount{OrderID: &processingPayment.OrderID}, nil)

	var updatedPayment *entity.Payment
	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *entity.Payment) error {
			updatedPayment = p
			return nil
		})

	response, err := uc.Execute(ctx, processingPayment.ID.String())

	require.NoError(t, err)
	require.NotNil(t, response)
	require.NotNil(t, updatedPayment)
	assert.Equal(t, true, updatedPayment.Metadata["escrow_created"])
	_, hasEscrowPending := updatedPayment.Metadata["escrow_pending"]
	assert.False(t, hasEscrowPending, "escrow_pending flag should be deleted when escrow already exists")
	assert.Equal(t, entity.CommissionStatusEscrowRetained, updatedPayment.CommissionStatus)
}

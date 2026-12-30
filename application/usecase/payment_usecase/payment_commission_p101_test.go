package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCheckPaymentStatusUsecase_P101_MarksCommissionEscrowRetained(t *testing.T) {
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

	var escrowUpdate *entity.Payment
	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *entity.Payment) error {
			if p.Metadata != nil {
				if created, ok := p.Metadata["escrow_created"].(bool); ok && created {
					copyPayment := *p
					escrowUpdate = &copyPayment
				}
			}
			return nil
		}).
		AnyTimes()

	mockOrderRepo.EXPECT().
		UpdateStatus(gomock.Any(), processingPayment.OrderID, "confirmed").
		Return(nil).
		AnyTimes()

	mockEscrowRepo.EXPECT().
		FindByOrderID(gomock.Any(), processingPayment.OrderID.String()).
		Return(nil, repository.ErrEscrowNotFound).
		AnyTimes()

	mockCommissionRateRepo.EXPECT().
		FindByShopAndType(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("not found")).
		AnyTimes()

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.OrderID.String()).
		Return(&entity.Order{
			ID:     processingPayment.OrderID.String(),
			ShopID: shop.ID.String(),
		}, nil).
		AnyTimes()

	mockEscrowRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	response, err := uc.Execute(ctx, processingPayment.ID.String())

	require.NoError(t, err)
	require.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusSuccess, response.Status)
	require.NotNil(t, escrowUpdate, "expected paymentRepo.Update to be called with escrow_created=true")
	assert.Equal(t, true, escrowUpdate.Metadata["escrow_created"])
	assert.Equal(t, entity.CommissionStatusEscrowRetained, escrowUpdate.CommissionStatus)
}

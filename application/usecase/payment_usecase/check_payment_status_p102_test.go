package paymentusecase_test

import (
	"context"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type p102ConditionalOrderRepo struct {
	repository.OrderRepository
	called            bool
	gotOrderID        uuid.UUID
	gotNewStatus      string
	gotAllowedCurrent []string
	updateStatusCalls int
	errToReturn       error
}

var _ repository.ConditionalOrderStatusUpdater = (*p102ConditionalOrderRepo)(nil)

func (r *p102ConditionalOrderRepo) UpdateOrderIfStatus(_ context.Context, _ *entity.Order, _ ...entity.OrderStatus) error {
	return nil
}


func (r *p102ConditionalOrderRepo) UpdateStatus(_ context.Context, _ uuid.UUID, _ string) error {
	r.updateStatusCalls++
	return nil
}

func (r *p102ConditionalOrderRepo) UpdateStatusIfCurrent(_ context.Context, orderID uuid.UUID, newStatus string, allowedCurrentStatuses ...string) error {
	r.called = true
	r.gotOrderID = orderID
	r.gotNewStatus = newStatus
	r.gotAllowedCurrent = append([]string(nil), allowedCurrentStatuses...)
	return r.errToReturn
}

func TestCheckPaymentStatusUsecase_P102_BlocksLateConfirmationOnCancelledOrder(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	orderRepo := &p102ConditionalOrderRepo{
		errToReturn: repository.ErrOrderStatusConflict,
	}
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockCommissionRateRepo := mockrepo.NewMockCommissionRateRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		orderRepo,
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
			ProviderRef: "TXN-P102",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 50000,
		}, nil)

	response, err := uc.Execute(ctx, processingPayment.ID.String())

	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrOrderStatusConflict)
	assert.Nil(t, response)

	assert.True(t, orderRepo.called)
	assert.Equal(t, 0, orderRepo.updateStatusCalls)
	assert.Equal(t, processingPayment.OrderID, orderRepo.gotOrderID)
	assert.Equal(t, string(entity.OrderStatusConfirmed), orderRepo.gotNewStatus)
	assert.Equal(t, []string{
		string(entity.OrderStatusPending),
		string(entity.OrderStatusPendingConfirmation),
		string(entity.OrderStatusConfirmed),
	}, orderRepo.gotAllowedCurrent)
}

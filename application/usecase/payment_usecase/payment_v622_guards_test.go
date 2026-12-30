package paymentusecase_test

import (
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
	"go.uber.org/mock/gomock"
)

func TestCheckPaymentStatusUsecase_V622_RejectsZeroOrNegativeAmountOnSuccess(t *testing.T) {
	testCases := []struct {
		name        string
		amountCents int64
	}{
		{name: "zero amount", amountCents: 0},
		{name: "negative amount", amountCents: -100},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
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

			processingPayment := createProcessingPayment(shop.ID, 10000)

			mockPaymentRepo.EXPECT().
				FindByID(gomock.Any(), processingPayment.ID).
				Return(processingPayment, nil)

			mockRegistry.EXPECT().
				Get(entity.ProviderYengaPay).
				Return(mockProvider, nil)

			mockProvider.EXPECT().
				CheckStatus(gomock.Any(), gomock.Any()).
				Return(&payment.PaymentStatus{
					ProviderRef: "TXN-V622",
					Status:      entity.PaymentStatusSuccess,
					AmountCents: tc.amountCents,
				}, nil)

			mockOrderRepo.EXPECT().UpdateStatus(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

			resp, err := uc.Execute(ctx, processingPayment.ID.String())

			assert.Error(t, err)
			assert.Nil(t, resp)
			assert.Contains(t, err.Error(), "payment amount mismatch")
		})
	}
}

func TestCheckPaymentStatusUsecase_V622_EnsureEscrowOnSuccess_DBError(t *testing.T) {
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

	processingPayment := createProcessingPayment(shop.ID, 10000)

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentStatus{
			ProviderRef: "TXN-V622-DB",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 10000,
		}, nil)

	mockOrderRepo.EXPECT().
		UpdateStatus(gomock.Any(), processingPayment.OrderID, string(entity.OrderStatusConfirmed)).
		Return(nil)

	mockEscrowRepo.EXPECT().
		FindByOrderID(gomock.Any(), processingPayment.OrderID.String()).
		Return(nil, errors.New("db connection lost"))

	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, processingPayment.ID.String())

	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "db connection lost")
}

func TestCheckPaymentStatusUsecase_V622_EnsureEscrowOnSuccess_NotFoundCreatesEscrow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		mockEscrowRepo,
		nil,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	processingPayment := createProcessingPayment(shop.ID, 10000)

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentStatus{
			ProviderRef: "TXN-V622-OK",
			Status:      entity.PaymentStatusSuccess,
			AmountCents: 10000,
		}, nil)

	mockOrderRepo.EXPECT().
		UpdateStatus(gomock.Any(), processingPayment.OrderID, string(entity.OrderStatusConfirmed)).
		Return(nil)

	mockEscrowRepo.EXPECT().
		FindByOrderID(gomock.Any(), processingPayment.OrderID.String()).
		Return(nil, repository.ErrEscrowNotFound)

	mockEscrowRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	resp, err := uc.Execute(ctx, processingPayment.ID.String())

	assert.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Equal(t, entity.PaymentStatusSuccess, resp.Status)
}

func TestCheckPaymentStatusUsecase_V622_PropagatesRecoveredProviderRefUpdateError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewCheckPaymentStatusUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		mockEscrowRepo,
		nil,
	)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	existingPayment := createProcessingPayment(shop.ID, 10000)
	existingPayment.Status = entity.PaymentStatusProcessing
	idRef := existingPayment.ID.String()
	existingPayment.ProviderRef = nil

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), existingPayment.ID).
		Return(existingPayment, nil)

	mockRegistry.EXPECT().
		Get(entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		CheckStatus(gomock.Any(), idRef).
		Return(&payment.PaymentStatus{
			ProviderRef: "YP-RECOVERED-123",
			Status:      entity.PaymentStatusProcessing,
			AmountCents: 10000,
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(errors.New("db write error"))

	resp, err := uc.Execute(ctx, existingPayment.ID.String())

	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "failed to persist recovered provider_ref")
}

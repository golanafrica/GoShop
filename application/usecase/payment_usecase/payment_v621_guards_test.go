package paymentusecase_test

import (
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestCheckPaymentStatusUsecase_V621_RejectsAmountMismatchOnSuccess(t *testing.T) {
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
			AmountCents: 10000,
		}, nil)

	// orderRepo.UpdateStatus and paymentRepo.Update must NOT be called
	mockOrderRepo.EXPECT().UpdateStatus(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

	response, err := uc.Execute(ctx, processingPayment.ID.String())

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "payment amount mismatch")
}

func TestCheckPaymentStatusUsecase_V621_PropagatesUpdateErrorOnFailed(t *testing.T) {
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
			ProviderRef:   "TXN-123",
			Status:        entity.PaymentStatusFailed,
			FailureReason: "insufficient funds",
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(errors.New("db write error"))

	response, err := uc.Execute(ctx, processingPayment.ID.String())

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "failed to persist payment status")
}

func TestCompletePaymentUsecase_V621_RejectsZeroAmountOnDone(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockCompletable := newMockProviderAndCompletable(ctrl)

	uc := paymentusecase.NewCompletePaymentUsecase(mockPaymentRepo, nil, mockRegistry, nil, nil)

	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	processingPayment := createProcessingPaymentWithMetadata(shop.ID, 50000)
	providerRef := "YENGA-REF-123"
	processingPayment.ProviderRef = &providerRef

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), processingPayment.ID).
		Return(processingPayment, nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockCompletable, nil)

	mockCompletable.EXPECT().
		CompletePayment(gomock.Any(), providerRef, "ORANGE", "+22670123456", "123456").
		Return(&payment.CompletePaymentResponse{
			Status:        "DONE",
			TransactionID: providerRef,
			Amount:        0,
		}, nil)

	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Times(0)

	req := createValidCompleteRequest(processingPayment.ID.String())
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
}

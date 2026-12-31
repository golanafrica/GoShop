package paymentusecase_test

import (
	"context"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestInitiatePaymentUsecase_MetadataHardeningAndCurrencyCoherence(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockProvider := mockusecase.NewMockProvider(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, err := uuid.Parse(orderID)
	require.NoError(t, err)

	testOrder := attachTestShop(ctx, createTestOrderWithItems(orderID, 50000))

	var capturedPayment *entity.Payment
	var capturedProviderReq *payment.PaymentRequest

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(testOrder, nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p *entity.Payment) error {
			capturedPayment = p
			return nil
		})

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, req *payment.PaymentRequest) (*payment.PaymentResponse, error) {
			capturedProviderReq = req
			return &payment.PaymentResponse{
				ProviderRef: "YENGA-REF-V624",
				Status:      entity.PaymentStatusProcessing,
			}, nil
		})

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	req.Metadata = map[string]interface{}{
		"escrow_pending": true,
		"ESCROW_PENDING": true,
		"reference_type": "tontine",
		"reference_id":   "spoofed-ref-id",
		"tranche_num":    2,
		"order_id":       "spoofed",
		"shop_id":        "spoofed",
		"operator":       "ORANGE",
		"flow":           "ONE_STEP",
		"otp":            "123456",
	}

	resp, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotNil(t, capturedPayment)
	require.NotNil(t, capturedProviderReq)

	// 1. newPayment.Metadata persists legitimate keys and blocks internal/sensitive keys
	assert.Equal(t, "ORANGE", capturedPayment.Metadata["operator"])
	assert.Equal(t, "ONE_STEP", capturedPayment.Metadata["flow"])
	for _, blockedKey := range []string{
		"escrow_pending",
		"ESCROW_PENDING",
		"reference_type",
		"reference_id",
		"tranche_num",
		"otp",
	} {
		_, exists := capturedPayment.Metadata[blockedKey]
		assert.False(t, exists, "newPayment.Metadata must not contain %q", blockedKey)
	}

	// 2. providerReq.Metadata preserves server order_id/shop_id, excludes internal keys, allows otp/operator/flow
	assert.Equal(t, orderID, capturedProviderReq.Metadata["order_id"])
	assert.Equal(t, testOrder.ShopID, capturedProviderReq.Metadata["shop_id"])
	assert.Equal(t, "123456", capturedProviderReq.Metadata["otp"])
	assert.Equal(t, "ORANGE", capturedProviderReq.Metadata["operator"])
	assert.Equal(t, "ONE_STEP", capturedProviderReq.Metadata["flow"])
	for _, excludedKey := range []string{
		"escrow_pending",
		"reference_type",
		"tranche_num",
	} {
		_, exists := capturedProviderReq.Metadata[excludedKey]
		assert.False(t, exists, "providerReq.Metadata must not contain %q", excludedKey)
	}

	// 3. Currency coherence
	assert.Equal(t, entity.CurrencyXOF, capturedPayment.Currency)
	assert.Equal(t, capturedPayment.Currency, capturedProviderReq.Currency)
}

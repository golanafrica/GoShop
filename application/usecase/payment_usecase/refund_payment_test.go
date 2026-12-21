package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// ============================================================
// HELPERS
// ============================================================

func createValidRefundRequest(paymentID string) *paymentdto.RefundPaymentRequest {
	return &paymentdto.RefundPaymentRequest{
		PaymentID:      paymentID,
		AmountCents:    0,
		Reason:         "Customer request",
		IdempotencyKey: "test-idempotency-key-" + uuid.New().String(),
	}
}

func createSuccessfulPayment(shopID uuid.UUID, amountCents int64) *entity.Payment {
	payment, _ := entity.NewPayment(shopID, uuid.New(), entity.ProviderYengaPay, amountCents)
	payment.MarkProcessing()
	payment.MarkSuccess("TXN-123")
	return payment
}

func createPartiallyRefundedPayment(shopID uuid.UUID, amountCents, alreadyRefunded int64) *entity.Payment {
	payment := createSuccessfulPayment(shopID, amountCents)
	payment.MarkPartiallyRefunded(alreadyRefunded)
	return payment
}

func paymentAfterReserve(base *entity.Payment, refundAmount int64, newStatus entity.PaymentStatus) *entity.Payment {
	clone := *base
	clone.RefundedAmountCents = base.RefundedAmountCents + refundAmount
	clone.Status = newStatus
	if clone.Metadata == nil {
		clone.Metadata = make(map[string]interface{})
	} else {
		md := make(map[string]interface{}, len(base.Metadata)+3)
		for k, v := range base.Metadata {
			md[k] = v
		}
		clone.Metadata = md
	}
	return &clone
}

func setupRefundTest(t *testing.T) (*mockrepo.MockPaymentRepository, *mockusecase.MockPaymentRegistry, *mockrepo.MockTxManager, *mockrepo.MockTx) {
	ctrl := gomock.NewController(t)

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockTxManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	mockTxManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil).AnyTimes()
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil).AnyTimes()
	mockPaymentRepo.EXPECT().WithTX(gomock.Any()).Return(mockPaymentRepo).AnyTimes()

	t.Cleanup(ctrl.Finish)
	return mockPaymentRepo, mockRegistry, mockTxManager, mockTx
}

// ============================================================
// TESTS : Validation & Multi-tenant
// ============================================================

func TestRefundPaymentUsecase_Validation_InvalidPaymentID(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      "invalid-uuid",
		AmountCents:    0,
		Reason:         "test",
		IdempotencyKey: "test-key",
	}
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid payment_id")
}

func TestRefundPaymentUsecase_MultiTenantError(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := context.Background()
	req := createValidRefundRequest(uuid.New().String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "multi-tenant")
}

// ============================================================
// TESTS : Règles métier
// ============================================================

func TestRefundPaymentUsecase_PaymentNotFound(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	paymentID := uuid.New()
	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(nil, errors.New("payment not found"))
	req := createValidRefundRequest(paymentID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "payment not found")
}

func TestRefundPaymentUsecase_PaymentNotBelongToShop(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	wrongShopPayment := createSuccessfulPayment(uuid.New(), 50000)
	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), wrongShopPayment.ID).Return(wrongShopPayment, nil)
	req := createValidRefundRequest(wrongShopPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "does not belong to current shop")
}

func TestRefundPaymentUsecase_PaymentNotRefundable(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	pendingPayment, _ := entity.NewPayment(shop.ID, uuid.New(), entity.ProviderYengaPay, 50000)
	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), pendingPayment.ID).Return(pendingPayment, nil)
	req := createValidRefundRequest(pendingPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "only successful or partially refunded payments can be refunded")
}

func TestRefundPaymentUsecase_AlreadyFullyRefunded(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	refundedPayment := createSuccessfulPayment(shop.ID, 50000)
	refundedPayment.MarkRefunded()
	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), refundedPayment.ID).Return(refundedPayment, nil)
	req := createValidRefundRequest(refundedPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already been fully refunded")
}

func TestRefundPaymentUsecase_RefundAmountExceedsRemaining(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	partialPayment := createPartiallyRefundedPayment(shop.ID, 50000, 30000)
	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), partialPayment.ID).Return(partialPayment, nil)

	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      partialPayment.ID.String(),
		AmountCents:    25000,
		Reason:         "Customer request",
		IdempotencyKey: "test-idempotency-key-" + uuid.New().String(),
	}
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds remaining refundable amount")
}

// ============================================================
// TESTS : Provider errors
// ============================================================

func TestRefundPaymentUsecase_ProviderNotFound(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(nil, errors.New("provider not found"))

	mockPaymentRepo.EXPECT().
		ReverseRefundAmountAndRecompute(gomock.Any(), successPayment.ID, int64(50000)).
		Return(true, nil)

	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundFailed, gomock.Any()).
		Return(nil)

	req := createValidRefundRequest(successPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "provider not found")
}

func TestRefundPaymentUsecase_ProviderRefundFailed(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)

	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(50000), gomock.Any(), gomock.Any()).
		Return(&payment.ErrRefundDefinitive{HTTPStatus: 422, Message: "insufficient funds"})

	mockPaymentRepo.EXPECT().
		ReverseRefundAmountAndRecompute(gomock.Any(), successPayment.ID, int64(50000)).
		Return(true, nil)

	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundFailed, gomock.Any()).
		Return(nil)

	req := createValidRefundRequest(successPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "refund rejected by provider")
}

func TestRefundPaymentUsecase_ProviderRefundUncertain_KeepsReservation(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)

	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(50000), gomock.Any(), gomock.Any()).
		Return(&payment.ErrRefundUncertain{HTTPStatus: 503, Cause: errors.New("temporary unavailable")})

	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundReconciliationRequired, gomock.Any()).
		Return(nil)

	req := createValidRefundRequest(successPayment.ID.String())
	_, err := uc.Execute(ctx, req)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "uncertain")
}

// ============================================================
// TESTS : Happy paths
// ============================================================

func TestRefundPaymentUsecase_Success_FullRefund(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)
	after := paymentAfterReserve(successPayment, 50000, entity.PaymentStatusRefunded)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)
	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(50000), gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(after, nil)
	// 🆕 P0-05 FIX : On attend désormais UpdatePaymentMetadata au lieu de Update
	mockPaymentRepo.EXPECT().UpdatePaymentMetadata(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundCompleted, "").
		Return(nil)

	req := createValidRefundRequest(successPayment.ID.String())
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusRefunded, response.Status)
	assert.Equal(t, int64(50000), response.AmountCents)
}

func TestRefundPaymentUsecase_Success_PartialRefund(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)
	after := paymentAfterReserve(successPayment, 30000, entity.PaymentStatusPartiallyRefunded)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(30000), entity.PaymentStatusPartiallyRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)
	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(30000), gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(after, nil)
	// 🆕 P0-05 FIX : On attend désormais UpdatePaymentMetadata au lieu de Update
	mockPaymentRepo.EXPECT().UpdatePaymentMetadata(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error {
		assert.Equal(t, "Partial refund", metadata["last_refund_reason"])
		assert.Equal(t, int64(30000), metadata["last_refund_amount"])
		assert.Equal(t, int64(30000), metadata["total_refunded_amount"])
		return nil
	})
	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundCompleted, "").
		Return(nil)

	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      successPayment.ID.String(),
		AmountCents:    30000,
		Reason:         "Partial refund",
		IdempotencyKey: "test-idempotency-key-" + uuid.New().String(),
	}
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusPartiallyRefunded, response.Status)
}

func TestRefundPaymentUsecase_Success_MultiplePartialRefunds(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	partialPayment := createPartiallyRefundedPayment(shop.ID, 50000, 20000)
	after := paymentAfterReserve(partialPayment, 15000, entity.PaymentStatusPartiallyRefunded)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), partialPayment.ID).Return(partialPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), partialPayment.ID, int64(15000), entity.PaymentStatusPartiallyRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)
	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(15000), gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), partialPayment.ID).Return(after, nil)
	// 🆕 P0-05 FIX : On attend désormais UpdatePaymentMetadata au lieu de Update
	mockPaymentRepo.EXPECT().UpdatePaymentMetadata(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error {
		assert.Equal(t, "Second partial refund", metadata["last_refund_reason"])
		assert.Equal(t, int64(15000), metadata["last_refund_amount"])
		assert.Equal(t, int64(35000), metadata["total_refunded_amount"])
		return nil
	})
	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundCompleted, "").
		Return(nil)

	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      partialPayment.ID.String(),
		AmountCents:    15000,
		Reason:         "Second partial refund",
		IdempotencyKey: "test-idempotency-key-" + uuid.New().String(),
	}
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusPartiallyRefunded, response.Status)
}

func TestRefundPaymentUsecase_Success_FinalPartialRefundBecomesFull(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	partialPayment := createPartiallyRefundedPayment(shop.ID, 50000, 20000)
	after := paymentAfterReserve(partialPayment, 30000, entity.PaymentStatusRefunded)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), partialPayment.ID).Return(partialPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), partialPayment.ID, int64(30000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)
	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(30000), gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), partialPayment.ID).Return(after, nil)
	// 🆕 P0-05 FIX : On attend désormais UpdatePaymentMetadata au lieu de Update
	mockPaymentRepo.EXPECT().UpdatePaymentMetadata(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error {
		assert.Equal(t, "Final partial refund", metadata["last_refund_reason"])
		assert.Equal(t, int64(30000), metadata["last_refund_amount"])
		assert.Equal(t, int64(50000), metadata["total_refunded_amount"])
		return nil
	})
	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundCompleted, "").
		Return(nil)

	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      partialPayment.ID.String(),
		AmountCents:    30000,
		Reason:         "Final partial refund",
		IdempotencyKey: "test-idempotency-key-" + uuid.New().String(),
	}
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusRefunded, response.Status)
}

func TestRefundPaymentUsecase_Success_WithMetadata(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	mockProvider := mockusecase.NewMockProvider(gomock.NewController(t))
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)
	after := paymentAfterReserve(successPayment, 50000, entity.PaymentStatusRefunded)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(true, nil)

	mockRegistry.EXPECT().Get(entity.ProviderYengaPay).Return(mockProvider, nil)
	mockProvider.EXPECT().
		Refund(gomock.Any(), "TXN-123", int64(50000), gomock.Any(), gomock.Any()).
		Return(nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(after, nil)
	// 🆕 P0-05 FIX : On attend désormais UpdatePaymentMetadata au lieu de Update
	mockPaymentRepo.EXPECT().UpdatePaymentMetadata(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error {
		assert.NotNil(t, metadata)
		assert.Equal(t, "Customer request", metadata["last_refund_reason"])
		assert.Equal(t, int64(50000), metadata["last_refund_amount"])
		assert.Equal(t, int64(50000), metadata["total_refunded_amount"])
		return nil
	})
	mockPaymentRepo.EXPECT().
		UpdatePaymentRefundStatus(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), entity.PaymentRefundCompleted, "").
		Return(nil)

	req := createValidRefundRequest(successPayment.ID.String())
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusRefunded, response.Status)
}

func TestRefundPaymentUsecase_ConcurrentReservationRejected(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)
	successPayment := createSuccessfulPayment(shop.ID, 50000)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, gomock.Any()).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(nil)
	mockPaymentRepo.EXPECT().
		AddRefundAmount(gomock.Any(), successPayment.ID, int64(50000), entity.PaymentStatusRefunded).
		Return(false, nil)

	req := createValidRefundRequest(successPayment.ID.String())
	_, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds remaining refundable amount")
}

func TestRefundPaymentUsecase_IdempotencyUniqueViolation_Recovery(t *testing.T) {
	mockPaymentRepo, mockRegistry, mockTxManager, _ := setupRefundTest(t)
	uc := paymentusecase.NewLegacyRefundSimulationForTest(mockPaymentRepo, mockRegistry, mockTxManager)
	ctx := createTestContextForPayment()
	shop, _ := tenant.FromContext(ctx)

	successPayment := createSuccessfulPayment(shop.ID, 50000)
	idemKey := "test-idempotency-key-" + uuid.New().String()

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), successPayment.ID).Return(successPayment, nil)
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, idemKey).
		Return(nil, nil)
	mockPaymentRepo.EXPECT().
		CreatePaymentRefund(gomock.Any(), gomock.Any()).
		Return(errors.New(`duplicate key value violates unique constraint "uq_payment_refund_idempotency" (23505)`))

	existingRefund := &entity.PaymentRefund{
		PaymentID:      successPayment.ID,
		AmountCents:    50000,
		Status:         entity.PaymentRefundCompleted,
		IdempotencyKey: idemKey,
	}
	mockPaymentRepo.EXPECT().
		FindPaymentRefundByIdempotency(gomock.Any(), shop.ID, idemKey).
		Return(existingRefund, nil)
	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), successPayment.ID).
		Return(successPayment, nil)

	req := &paymentdto.RefundPaymentRequest{
		PaymentID:      successPayment.ID.String(),
		AmountCents:    50000,
		Reason:         "Customer request",
		IdempotencyKey: idemKey,
	}

	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusSuccess, response.Status)
}

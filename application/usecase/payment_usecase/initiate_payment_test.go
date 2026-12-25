package paymentusecase_test

import (
	"context"
	"errors"
	"testing"
	"Goshop/domain/tenant"

	paymentdto "Goshop/application/dto/payment_dto"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// ============================================================
// 🆕 v4.4.9 : TESTS UNITAIRES - INITIATE PAYMENT USECASE
// ============================================================

// ============================================================
// HELPERS
// ============================================================

func createTestOrderWithItems(orderID string, totalCents int64) *entity.Order {
	return &entity.Order{
		ID:            orderID,
		TotalCents:    totalCents,
		PaymentMethod: "mobile_money",
		Status:        "pending",
		Items: []*entity.OrderItem{
			{
				ID:         uuid.New().String(),
				PriceCents: totalCents,
				Quantity:   1,
			},
		},
	}
}

func createValidInitiateRequest(orderID string) *paymentdto.InitiatePaymentRequest {
	return &paymentdto.InitiatePaymentRequest{
		OrderID:     orderID,
		Provider:    entity.ProviderYengaPay,
		PhoneNumber: "+22670123456",
		CallbackURL: "https://example.com/callback",
	}
}

func attachTestShop(ctx context.Context, order *entity.Order) *entity.Order {
	if shop, err := tenant.FromContext(ctx); err == nil {
		order.ShopID = shop.ID.String()
	}
	return order
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Multi-tenant
// ============================================================

func TestInitiatePaymentUsecase_MultiTenantError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil, // shopPaymentRepo
		mockEscrowRepo,
	)

	ctx := context.Background()
	req := createValidInitiateRequest(uuid.New().String())

	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "multi-tenant")
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Validation
// ============================================================

func TestInitiatePaymentUsecase_InvalidOrderID(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	req := &paymentdto.InitiatePaymentRequest{
		OrderID:     "invalid-uuid",
		Provider:    entity.ProviderYengaPay,
		PhoneNumber: "+22670123456",
	}

	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "invalid order_id")
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Repository errors
// ============================================================

func TestInitiatePaymentUsecase_OrderNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(nil, errors.New("order not found"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "order not found")
}

func TestInitiatePaymentUsecase_ExistingActivePayment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	existingPayment, _ := entity.NewPayment(uuid.New(), orderUUID, entity.ProviderYengaPay, 50000)
	existingPayment.MarkProcessing()

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{existingPayment}, nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "order already has an active payment")
}

func TestInitiatePaymentUsecase_OrderTotalZero(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	zeroOrder := &entity.Order{
		ID:     orderID,
		Status: "pending",
		Items:  []*entity.OrderItem{},
	}

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, zeroOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "order total must be positive")
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Provider errors
// ============================================================

func TestInitiatePaymentUsecase_ProviderNotAvailable(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	// No Create or provider initiation is expected when unavailable.
	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(nil, errors.New("provider not available"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "provider not available")
}

func TestInitiatePaymentUsecase_ProviderInitiationFailed(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(nil, errors.New("insufficient funds"))

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "initiate payment with provider")
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Happy paths
// ============================================================

func TestInitiatePaymentUsecase_Success(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-123",
			Status:      entity.PaymentStatusProcessing,
			USSDCode:    "*123#",
			Metadata: map[string]interface{}{
				"notification": "Dial *123# to complete payment",
			},
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "YENGA-REF-123", response.ProviderRef)
	assert.Equal(t, entity.PaymentStatusProcessing, response.Status)
	assert.Equal(t, "*123#", response.USSDCode)
	assert.NotEmpty(t, response.PaymentID)
	assert.NotZero(t, response.ExpiresAt)
}

func TestInitiatePaymentUsecase_Success_WithCustomerEmail(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-456",
			Status:      entity.PaymentStatusProcessing,
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	req.CustomerEmail = "customer@example.com"
	req.Description = "Payment for order"

	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "YENGA-REF-456", response.ProviderRef)
}

func TestInitiatePaymentUsecase_Success_WithMetadata(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-789",
			Status:      entity.PaymentStatusProcessing,
			Metadata: map[string]interface{}{
				"otp":          "123456",
				"notification": "Enter OTP to complete",
			},
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	req.Metadata = map[string]interface{}{
		"custom_field": "custom_value",
	}

	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "YENGA-REF-789", response.ProviderRef)
	assert.NotNil(t, response.Metadata)
}

// ============================================================
// TESTS : InitiatePaymentUsecase - Zones non couvertes
// ============================================================

func TestInitiatePaymentUsecase_CheckExistingPaymentsError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return(nil, errors.New("database error"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "check existing payments")
}

func TestInitiatePaymentUsecase_SavePaymentError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)

	uc := paymentusecase.NewInitiatePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockProvider := mockusecase.NewMockProvider(ctrl)
	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(errors.New("database error"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "save payment")
}

func TestInitiatePaymentUsecase_UpdatePaymentError(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-123",
			Status:      entity.PaymentStatusProcessing,
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(errors.New("database error"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "update payment")
}

func TestInitiatePaymentUsecase_EmptyProviderRef(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "",
			Status:      entity.PaymentStatusPending,
			USSDCode:    "*123#",
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Empty(t, response.ProviderRef)
	assert.Equal(t, entity.PaymentStatusProcessing, response.Status)
}

// ============================================================
// TEST : InitiatePaymentUsecase - Constructor with ShopSettings (using nil)
// ============================================================

func TestInitiatePaymentUsecase_WithNilShopPaymentSettings(t *testing.T) {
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
		nil, // shopPaymentRepo = nil
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-SHOP",
			Status:      entity.PaymentStatusProcessing,
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "YENGA-REF-SHOP", response.ProviderRef)
}

func TestInitiatePaymentUsecase_DatabaseFailure(t *testing.T) {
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
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil)

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-123",
			Status:      entity.PaymentStatusProcessing,
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(errors.New("connection lost"))

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "update payment")
}

// ============================================================
// TESTS : InitiatePaymentUsecase - ONE_STEP Escrow Failure (PR 4 Audit)
// ============================================================

func TestInitiatePaymentUsecase_OneStepEscrowCreationFails(t *testing.T) {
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
		nil, // shopPaymentRepo
		mockEscrowRepo,
	)

	ctx := createTestContextForPayment()
	orderID := uuid.New().String()
	orderUUID, _ := uuid.Parse(orderID)

	testOrder := createTestOrderWithItems(orderID, 50000)

	// 🛡️ PR 4 AUDIT : FindByID peut être appelé plusieurs fois (récupération initiale + tentative de confirmation commande)
	mockOrderRepo.EXPECT().
		FindByID(gomock.Any(), orderID).
		Return(attachTestShop(ctx, testOrder), nil).
		AnyTimes()

	mockPaymentRepo.EXPECT().
		FindByOrderID(gomock.Any(), orderUUID).
		Return([]*entity.Payment{}, nil)

	mockPaymentRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockProvider, nil)

	// 🛡️ Le provider retourne un succès immédiat (ONE_STEP)
	mockProvider.EXPECT().
		InitiatePayment(gomock.Any(), gomock.Any()).
		Return(&payment.PaymentResponse{
			ProviderRef: "YENGA-REF-ONE-STEP",
			Status:      entity.PaymentStatusSuccess,
		}, nil)

	// 🛡️ La création de l'escrow ÉCHOUÉ
	mockEscrowRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(errors.New("database connection lost"))

	// 🛡️ PR 4 AUDIT : Le paiement est marqué comme SUCCÈS avec un flag escrow_pending, PAS ÉCHOUÉ.
	// Cela empêche le double prélèvement et permet une réconciliation ultérieure.
	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		Return(nil)

	// La confirmation de commande est "best effort", on l'autorise sans bloquer le test
	mockOrderRepo.EXPECT().
		UpdateOrder(gomock.Any(), gomock.Any()).
		Return(nil).
		AnyTimes()

	req := createValidInitiateRequest(orderID)
	response, err := uc.Execute(ctx, req)

	// 🛡️ PR 4 AUDIT : Le usecase NE DOIT PAS retourner d'erreur, car le paiement a réussi côté provider.
	// Il retourne une réponse de succès, et c'est au système de réconciliation de gérer le flag escrow_pending.
	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, entity.PaymentStatusSuccess, response.Status)
	assert.Equal(t, "YENGA-REF-ONE-STEP", response.ProviderRef)
}

func TestInitiatePaymentUsecase_OrangeDirectUnqualifiedDoesNotPersist(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	registry := payment.NewRegistry()
	// Defense in depth: even if wired by mistake, the disabled boundary
	// must never create a local pending payment or start an external call.
	assert.NoError(t, registry.Register(&payment.OrangeMoneyBFDirectProvider{}))
	uc := paymentusecase.NewInitiatePaymentUsecase(paymentRepo, orderRepo, registry, nil, escrowRepo)
	ctx := createTestContextForPayment()
	orderID := uuid.NewString()
	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(attachTestShop(ctx, createTestOrderWithItems(orderID, 100000)), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), uuid.MustParse(orderID)).Return([]*entity.Payment{}, nil)
	req := createValidInitiateRequest(orderID)
	req.Provider = entity.ProviderOrangeMoney
	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	assert.ErrorContains(t, err, "provider not available")
	// gomock fails the test on any unexpected write or escrow action.
}

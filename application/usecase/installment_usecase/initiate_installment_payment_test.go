package installmentusecase_test

import (
	"context"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type stubInstallmentExecutor struct {
	calls    int
	lastReq  installmentusecase.ProcessPaymentRequest
	err      error
}

func (s *stubInstallmentExecutor) Execute(_ context.Context, req installmentusecase.ProcessPaymentRequest) error {
	s.calls++
	s.lastReq = req
	return s.err
}

func TestInitiateInstallmentPayment_SequentialTranchesNoCollision(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 4000, time.Now().UTC().Add(24*time.Hour))
	tranche2 := entity.NewOrderInstallment(orderUUID.String(), 2, 6000, time.Now().UTC().Add(48*time.Hour))

	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1, tranche2}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	var created []*entity.Payment

	// Tranche 1
	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return(nil, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		created = append(created, p)
		return nil
	})
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req *payment.PaymentRequest) (*payment.PaymentResponse, error) {
		assert.Equal(t, int64(4000), req.AmountCents)
		assert.Equal(t, 1, req.Metadata["tranche_num"])
		return &payment.PaymentResponse{
			ProviderRef: "OM-TRANCHE-1",
			Status:      entity.PaymentStatusProcessing,
		}, nil
	})
	paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	resp1, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shopUUID.String(),
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		Provider:    entity.ProviderOrangeMoney,
		PhoneNumber: "70000001",
	})
	require.NoError(t, err)
	require.NotNil(t, resp1)
	require.Len(t, created, 1)

	p1 := created[0]
	require.NotNil(t, p1.ReferenceType)
	require.NotNil(t, p1.ReferenceID)
	assert.Equal(t, "installment", *p1.ReferenceType)
	assert.Equal(t, tranche1.ID, *p1.ReferenceID)
	assert.Equal(t, entity.CommissionStatusEscrowRetained, p1.CommissionStatus)
	assert.Equal(t, tranche1.AmountCents, p1.AmountCents)
	assert.Equal(t, 1, p1.Metadata["tranche_num"])
	assert.False(t, resp1.Settled)

	// Tranche 2 on same order with tranche 1 payment already active (no collision)
	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return([]*entity.Payment{p1}, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		created = append(created, p)
		return nil
	})
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req *payment.PaymentRequest) (*payment.PaymentResponse, error) {
		assert.Equal(t, int64(6000), req.AmountCents)
		assert.Equal(t, 2, req.Metadata["tranche_num"])
		return &payment.PaymentResponse{
			ProviderRef: "OM-TRANCHE-2",
			Status:      entity.PaymentStatusProcessing,
		}, nil
	})
	paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	resp2, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shopUUID.String(),
		OrderID:     orderUUID.String(),
		TrancheNum:  2,
		Provider:    entity.ProviderOrangeMoney,
		PhoneNumber: "70000001",
	})
	require.NoError(t, err)
	require.NotNil(t, resp2)
	require.Len(t, created, 2)

	p2 := created[1]
	require.NotNil(t, p2.ReferenceType)
	require.NotNil(t, p2.ReferenceID)
	assert.Equal(t, "installment", *p2.ReferenceType)
	assert.Equal(t, tranche2.ID, *p2.ReferenceID)
	assert.Equal(t, entity.CommissionStatusEscrowRetained, p2.CommissionStatus)
	assert.Equal(t, tranche2.AmountCents, p2.AmountCents)
	assert.Equal(t, 2, p2.Metadata["tranche_num"])
	assert.NotEqual(t, p1.ID, p2.ID)
	assert.False(t, resp2.Settled)
}

func TestInitiateInstallmentPayment_RejectsAlreadyPaidTranche(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))
	tranche1.MarkPaid("PAID-REF-1")

	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:     shopUUID.String(),
		OrderID:    orderUUID.String(),
		TrancheNum: 1,
		Provider:   entity.ProviderOrangeMoney,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "already paid")
}

func TestInitiateInstallmentPayment_RejectsDuplicateActivePayment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	refType := "installment"
	refID := tranche1.ID
	existing := &entity.Payment{
		ID:            uuid.New(),
		ShopID:        shopUUID,
		OrderID:       orderUUID,
		ReferenceType: &refType,
		ReferenceID:   &refID,
		Status:        entity.PaymentStatusProcessing,
	}

	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return([]*entity.Payment{existing}, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:     shopUUID.String(),
		OrderID:    orderUUID.String(),
		TrancheNum: 1,
		Provider:   entity.ProviderOrangeMoney,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, installmentusecase.ErrInstallmentPaymentInProgress)
}

func TestInitiateInstallmentPayment_RejectsCrossShopAccess(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	otherShopUUID := uuid.New()
	orderUUID := uuid.New()

	instRepo := &proofOrderInstallmentRepo{}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), otherShopUUID.String()), nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:     shopUUID.String(),
		OrderID:    orderUUID.String(),
		TrancheNum: 1,
		Provider:   entity.ProviderOrangeMoney,
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "does not belong to shop")
}

func TestInitiateInstallmentPayment_OneStepSuccessSettlesTranche(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	executor := &stubInstallmentExecutor{}

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	).WithProcessInstallmentPaymentUC(executor)

	var createdPayment *entity.Payment
	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return(nil, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		createdPayment = p
		return nil
	})
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).Return(&payment.PaymentResponse{
		ProviderRef: "OM-ONESTEP-1",
		Status:      entity.PaymentStatusSuccess,
	}, nil)
	paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shopUUID.String(),
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		Provider:    entity.ProviderOrangeMoney,
		PhoneNumber: "70000001",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotNil(t, createdPayment)
	assert.True(t, resp.Settled)
	assert.Equal(t, entity.PaymentStatusSuccess, resp.Status)
	assert.Equal(t, "OM-ONESTEP-1", resp.ProviderRef)
	assert.Equal(t, 1, executor.calls)
	assert.Equal(t, orderUUID.String(), executor.lastReq.OrderID)
	assert.Equal(t, 1, executor.lastReq.TrancheNum)
	assert.Equal(t, "OM-ONESTEP-1", executor.lastReq.PaymentRef)
	assert.Equal(t, int64(5000), executor.lastReq.AmountCents)
	assert.Equal(t, shopUUID.String(), executor.lastReq.ShopID)
	assert.Equal(t, createdPayment.ID.String(), executor.lastReq.PaymentID)
	assert.Equal(t, string(entity.ProviderOrangeMoney), executor.lastReq.Provider)
	assert.Equal(t, string(entity.CurrencyXOF), executor.lastReq.Currency)
}

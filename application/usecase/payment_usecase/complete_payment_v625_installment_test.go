package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type v625InstallmentCall struct {
	shopID      string
	orderID     string
	trancheNum  int
	paymentID   string
	providerRef string
	amountCents int64
}

type v625MockInstallmentProcessor struct {
	calls     []v625InstallmentCall
	returnErr error
	onCall    func()
}

func (m *v625MockInstallmentProcessor) ProcessConfirmedInstallmentPayment(
	ctx context.Context,
	shopID, orderID string,
	trancheNum int,
	paymentID, providerRef string,
	amountCents int64,
) error {
	if m.onCall != nil {
		m.onCall()
	}
	m.calls = append(m.calls, v625InstallmentCall{
		shopID:      shopID,
		orderID:     orderID,
		trancheNum:  trancheNum,
		paymentID:   paymentID,
		providerRef: providerRef,
		amountCents: amountCents,
	})
	return m.returnErr
}

func newV625InstallmentProcessingPayment(shopID, orderID uuid.UUID, providerRef string, amountCents int64, trancheNum interface{}) *entity.Payment {
	p, _ := entity.NewPayment(shopID, orderID, entity.ProviderYengaPay, amountCents)
	_ = p.MarkProcessing()
	refType := "installment"
	p.ReferenceType = &refType
	p.ProviderRef = &providerRef
	phone := "+22670123456"
	p.CustomerPhone = &phone
	p.Metadata = map[string]interface{}{
		"operator":       "ORANGE",
		"escrow_pending": true,
	}
	if trancheNum != nil {
		p.Metadata["tranche_num"] = trancheNum
	}
	return p
}

func TestCompletePaymentUsecase_V625_InstallmentRouting_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockCompletable := newMockProviderAndCompletable(ctrl)

	var callOrder []string
	processor := &v625MockInstallmentProcessor{
		onCall: func() {
			callOrder = append(callOrder, "installment_processor")
		},
	}

	uc := paymentusecase.NewCompletePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	).WithInstallmentProcessor(processor)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)

	orderID := uuid.New()
	providerRef := "pi_v625_installment_001"
	const amountCents int64 = 50000
	const trancheNum = 2

	pay := newV625InstallmentProcessingPayment(shop.ID, orderID, providerRef, amountCents, trancheNum)

	mockPaymentRepo.EXPECT().
		FindByID(gomock.Any(), pay.ID).
		Return(pay, nil)

	mockRegistry.EXPECT().
		GetAvailable(gomock.Any(), entity.ProviderYengaPay).
		Return(mockCompletable, nil)

	mockCompletable.EXPECT().
		CompletePayment(gomock.Any(), providerRef, "ORANGE", "+22670123456", "123456").
		Return(&payment.CompletePaymentResponse{
			Status:        "DONE",
			Amount:        amountCents / 100,
			TransactionID: "tx_v625_001",
		}, nil)

	mockPaymentRepo.EXPECT().
		Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, updated *entity.Payment) error {
			callOrder = append(callOrder, "payment_update")
			assert.Equal(t, entity.PaymentStatusSuccess, updated.Status)
			assert.Equal(t, entity.CommissionStatusEscrowRetained, updated.CommissionStatus)
			_, hasEscrowPending := updated.Metadata["escrow_pending"]
			assert.False(t, hasEscrowPending, "escrow_pending must be removed")
			return nil
		}).
		Times(1)

	// Zéro appel à escrowRepo.Create et zéro confirmation directe de commande
	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
	mockOrderRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Times(0)
	mockOrderRepo.EXPECT().UpdateOrder(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, createValidCompleteRequest(pay.ID.String()))
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, entity.PaymentStatusSuccess, resp.Status)

	require.Equal(t, []string{"payment_update", "installment_processor"}, callOrder)
	require.Len(t, processor.calls, 1)
	assert.Equal(t, v625InstallmentCall{
		shopID:      shop.ID.String(),
		orderID:     orderID.String(),
		trancheNum:  trancheNum,
		paymentID:   pay.ID.String(),
		providerRef: providerRef,
		amountCents: amountCents,
	}, processor.calls[0])
}

func TestCompletePaymentUsecase_V625_InstallmentMissingTrancheNum(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockCompletable := newMockProviderAndCompletable(ctrl)

	processor := &v625MockInstallmentProcessor{}

	uc := paymentusecase.NewCompletePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	).WithInstallmentProcessor(processor)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)

	pay := newV625InstallmentProcessingPayment(shop.ID, uuid.New(), "pi_v625_missing_tranche", 25000, nil)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), pay.ID).Return(pay, nil)
	mockRegistry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderYengaPay).Return(mockCompletable, nil)
	mockCompletable.EXPECT().
		CompletePayment(gomock.Any(), "pi_v625_missing_tranche", "ORANGE", "+22670123456", "123456").
		Return(&payment.CompletePaymentResponse{
			Status:        "DONE",
			Amount:        250,
			TransactionID: "tx_v625_missing",
		}, nil)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
	mockOrderRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, createValidCompleteRequest(pay.ID.String()))
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "tranche_num")
	assert.Empty(t, processor.calls)
}

func TestCompletePaymentUsecase_V625_InstallmentProcessorError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockPaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	mockOrderRepo := mockrepo.NewMockOrderRepository(ctrl)
	mockEscrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	mockRegistry := mockusecase.NewMockPaymentRegistry(ctrl)
	mockCompletable := newMockProviderAndCompletable(ctrl)

	expectedErr := errors.New("installment engine failure")
	processor := &v625MockInstallmentProcessor{returnErr: expectedErr}

	uc := paymentusecase.NewCompletePaymentUsecase(
		mockPaymentRepo,
		mockOrderRepo,
		mockRegistry,
		nil,
		mockEscrowRepo,
	).WithInstallmentProcessor(processor)

	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)

	pay := newV625InstallmentProcessingPayment(shop.ID, uuid.New(), "pi_v625_proc_err", 30000, 1)

	mockPaymentRepo.EXPECT().FindByID(gomock.Any(), pay.ID).Return(pay, nil)
	mockRegistry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderYengaPay).Return(mockCompletable, nil)
	mockCompletable.EXPECT().
		CompletePayment(gomock.Any(), "pi_v625_proc_err", "ORANGE", "+22670123456", "123456").
		Return(&payment.CompletePaymentResponse{
			Status:        "DONE",
			Amount:        300,
			TransactionID: "tx_v625_err",
		}, nil)
	mockPaymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	mockEscrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
	mockOrderRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(ctx, createValidCompleteRequest(pay.ID.String()))
	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, expectedErr)
	require.Len(t, processor.calls, 1)
}

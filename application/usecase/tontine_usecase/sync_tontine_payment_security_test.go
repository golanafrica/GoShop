package tontineusecase_test

import (
	"context"
	"testing"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestSyncTontinePayment_RejectsSpoofedProviderIntent(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := tontineusecase.NewSyncTontinePaymentUsecase(paymentRepo, groupRepo, registry, nil, txManager)

	existing := &entity.TontinePayment{
		ID:               "tp-1",
		CustomerID:       "cust-1",
		Status:           entity.TontinePaymentProcessing,
		ProviderIntentID: "intent-legit",
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByIDUnscopedForUpdate(gomock.Any(), "tp-1").Return(existing, nil)

	resp, err := uc.Execute(context.Background(), &tontineusecase.SyncPaymentRequest{
		PaymentID:      "tp-1",
		CustomerID:     "cust-1",
		ProviderIntent: "intent-attacker",
	})

	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "provider_intent does not match payment")
}

func TestSyncTontinePayment_RejectsNilYengaPayReference(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := tontineusecase.NewSyncTontinePaymentUsecase(paymentRepo, groupRepo, registry, nil, txManager)

	existing := &entity.TontinePayment{
		ID:                "tp-2",
		CustomerID:        "cust-1",
		Status:            entity.TontinePaymentProcessing,
		ProviderIntentID:  "intent-2",
		YengaPayReference: nil,
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByIDUnscopedForUpdate(gomock.Any(), "tp-2").Return(existing, nil)
	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderYengaPay).Return(provider, nil)
	provider.EXPECT().CheckStatus(gomock.Any(), "intent-2").Return(&payment.PaymentStatus{
		ProviderRef: "ext-2",
		Status:      entity.PaymentStatusSuccess,
	}, nil)

	resp, err := uc.Execute(context.Background(), &tontineusecase.SyncPaymentRequest{
		PaymentID:  "tp-2",
		CustomerID: "cust-1",
	})

	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "payment has no provider reference")
}

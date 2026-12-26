package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestProcessTontineWebhook_RejectsAmountMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, nil, nil, txManager,
	)

	shopID := uuid.New()
	ref := "TONTINE:12345678:1:abcdef12"
	p := &entity.TontinePayment{
		ID:          "tp-amt-1",
		GroupID:     "grp-1",
		CycleNumber: 1,
		AmountCents: 10000,
		Status:      entity.TontinePaymentProcessing,
	}
	grp := &entity.TontineGroup{ID: "grp-1", ShopID: shopID.String(), Status: entity.TontineStatusActive}
	shop := &entity.Shop{ID: shopID, Slug: "shop-test"}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), ref).Return(p, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "grp-1").Return(grp, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shopID).Return(shop, nil)

	err := uc.ExecuteWithAmount(context.Background(), ref, "txn-1", entity.PaymentStatusSuccess, 5000, "XOF")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation))
	assert.Contains(t, err.Error(), "amount mismatch")
}

func TestProcessTontineWebhook_RejectsCurrencyMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, nil, nil, txManager,
	)

	shopID := uuid.New()
	ref := "TONTINE:12345678:1:abcdef12"
	p := &entity.TontinePayment{
		ID:          "tp-cur-1",
		GroupID:     "grp-1",
		CycleNumber: 1,
		AmountCents: 10000,
		Status:      entity.TontinePaymentProcessing,
	}
	grp := &entity.TontineGroup{ID: "grp-1", ShopID: shopID.String(), Status: entity.TontineStatusActive}
	shop := &entity.Shop{ID: shopID, Slug: "shop-test"}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), ref).Return(p, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "grp-1").Return(grp, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shopID).Return(shop, nil)

	err := uc.ExecuteWithAmount(context.Background(), ref, "txn-2", entity.PaymentStatusSuccess, 10000, "EUR")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation))
	assert.Contains(t, err.Error(), "currency mismatch")
}

func TestProcessTontineWebhook_RejectsCycleMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, nil, nil, txManager,
	)

	ref := "TONTINE:12345678:2:abcdef12"
	p := &entity.TontinePayment{
		ID:          "tp-cyc-1",
		GroupID:     "grp-1",
		CycleNumber: 1, // Différent du cycle 2 dans la référence
		AmountCents: 10000,
		Status:      entity.TontinePaymentProcessing,
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), ref).Return(p, nil)

	err := uc.ExecuteWithAmount(context.Background(), ref, "txn-3", entity.PaymentStatusSuccess, 10000, "XOF")
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookValidation))
	assert.Contains(t, err.Error(), "cycle mismatch")
}

package paymentusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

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
// HELPERS
// ============================================================

func createTontinePayment(groupID string, cycleNumber int) *entity.TontinePayment {
	return &entity.TontinePayment{
		ID:          uuid.New().String(),
		GroupID:     groupID,
		CycleNumber: cycleNumber,
		AmountCents: 50000,
		Status:      entity.TontinePaymentPending,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
}

func createTontineGroup(shopID string, totalCycles int) *entity.TontineGroup {
	return &entity.TontineGroup{
		ID:           uuid.New().String(),
		ShopID:       shopID,
		TotalCycles:  totalCycles,
		CurrentCycle: 1,
		Status:       entity.TontineStatusActive,
		ProductID:    uuid.New().String(),
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
}

func createTontineParticipant(groupID string, payoutPosition int) *entity.TontineParticipant {
	return &entity.TontineParticipant{
		ID:             uuid.New().String(),
		GroupID:        groupID,
		CustomerID:     uuid.New().String(),
		PayoutPosition: payoutPosition,
		Status:         entity.ParticipantStatusActive,
		JoinedAt:       time.Now(),
	}
}

func createTestShop() *entity.Shop {
	return &entity.Shop{
		ID:   uuid.New(),
		Name: "Test Shop",
		Slug: "test-shop",
	}
}

func newTontineWebhookUC(ctrl *gomock.Controller) (
	*paymentusecase.ProcessTontineWebhookUsecase,
	*mockrepo.MockTontinePaymentRepository,
	*mockrepo.MockTontineGroupRepository,
	*mockrepo.MockTontineParticipantRepository,
	*mockrepo.MockTontineVoucherRepository,
	*mockrepo.MockShopRepository,
	*mockrepo.MockTxManager,
) {
	mockTontinePaymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	mockTontineGroupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	mockTontineParticipantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	mockTontineVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockShopRepo := mockrepo.NewMockShopRepository(ctrl)
	mockTxManager := mockrepo.NewMockTxManager(ctrl)

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		mockTontinePaymentRepo, mockTontineGroupRepo, mockTontineParticipantRepo,
		mockTontineVoucherRepo, mockShopRepo, nil, nil, mockTxManager,
	)

	return uc, mockTontinePaymentRepo, mockTontineGroupRepo, mockTontineParticipantRepo,
		mockTontineVoucherRepo, mockShopRepo, mockTxManager
}

// ============================================================
// TESTS : Parsing errors
// ============================================================

func TestProcessTontineWebhookUsecase_InvalidReference(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, _, _, _, _, _, _ := newTontineWebhookUC(ctrl)
	err := uc.Execute(context.Background(), "ORDER:123", "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "parse tontine reference")
}

func TestProcessTontineWebhookUsecase_InvalidReferenceFormat(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, _, _, _, _, _, _ := newTontineWebhookUC(ctrl)
	err := uc.Execute(context.Background(), "TONTINE:abc:1", "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid tontine reference format")
}

// ============================================================
// TESTS : BeginTx Error
// ============================================================

func TestProcessTontineWebhookUsecase_BeginTxError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, _, _, _, _, _, txManager := newTontineWebhookUC(ctrl)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(nil, errors.New("db error"))
	err := uc.Execute(context.Background(), "TONTINE:abc12345:1:xyz67890", "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start transaction")
}

// ============================================================
// TESTS : Payment not found / already done
// ============================================================

func TestProcessTontineWebhookUsecase_PaymentNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, _, _, _, _, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(nil, errors.New("payment not found"))
	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tontine payment not found")
}

func TestProcessTontineWebhookUsecase_PaymentAlreadyDone(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uc, paymentRepo, groupRepo, _, voucherRepo, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	reference := "TONTINE:abc12345:1:xyz67890"
	donePayment := createTontinePayment("group-1", 1)
	donePayment.Status = entity.TontinePaymentDone
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(donePayment, nil)

	// ensureCycleSettled (recovery : voucher déjà là)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return(5, nil)
	voucherRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return([]*entity.TontineVoucher{{}}, nil)

	// markCycleCommissionsCollected (walletCreditor == nil → pas de crédit)
	paymentRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return([]*entity.TontinePayment{}, nil)

	groupRepo.EXPECT().AdvanceCycleIfCurrent(gomock.Any(), testGroup.ID, 1).Return(true, nil)

	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess)
	assert.NoError(t, err)
}

// ============================================================
// TESTS : Group/Shop not found
// ============================================================

func TestProcessTontineWebhookUsecase_GroupNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, _, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(nil, errors.New("group not found"))
	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tontine group not found")
}

func TestProcessTontineWebhookUsecase_ShopNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(nil, errors.New("shop not found"))
	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "shop not found")
}

// ============================================================
// TESTS : Status transitions
// ============================================================

func TestProcessTontineWebhookUsecase_StatusSuccess_MarkDone(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)
	// ensureCycleSettled (returns early because doneCount < totalCycles)
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return(2, nil)
	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_StatusFailed_MarkFailed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().UpdateStatus(gomock.Any(), pendingPayment.ID, entity.TontinePaymentFailed).Return(nil)
	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusFailed)
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_StatusUnknown_Ignored(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	err := uc.Execute(context.Background(), reference, "txn-123", entity.PaymentStatusPending)
	assert.NoError(t, err)
}

// ============================================================
// TESTS : Cycle completion
// ============================================================

func TestProcessTontineWebhookUsecase_CycleNotComplete_Waiting(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)
	// ensureCycleSettled (returns early)
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return(3, nil)
	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_CycleComplete_GenerateVoucher(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uc, paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	beneficiary := createTontineParticipant(testGroup.ID, 1)
	donePay := createTontinePayment(testGroup.ID, 1)
	donePay.Status = entity.TontinePaymentDone

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)

	// ensureCycleSettled expectations
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return(5, nil)
	voucherRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return([]*entity.TontineVoucher{}, nil)
	participantRepo.EXPECT().FindByPosition(gomock.Any(), testGroup.ID, 1).Return(beneficiary, nil)
	voucherRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

	paymentRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return([]*entity.TontinePayment{donePay}, nil)
	paymentRepo.EXPECT().UpdateTontineCommissionStatus(gomock.Any(), donePay.ID, entity.CommissionStatusCollected, nil).Return(nil)

	groupRepo.EXPECT().AdvanceCycleIfCurrent(gomock.Any(), testGroup.ID, 1).Return(true, nil)

	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_LastCycle_CompleteGroup(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uc, paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	reference := "TONTINE:abc12345:5:xyz67890"
	pendingPayment := createTontinePayment("group-1", 5)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testGroup.CurrentCycle = 5
	testShop := createTestShop()
	beneficiary := createTontineParticipant(testGroup.ID, 5)
	donePay := createTontinePayment(testGroup.ID, 5)
	donePay.Status = entity.TontinePaymentDone

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)

	// ensureCycleSettled expectations
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 5).Return(5, nil)
	voucherRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 5).Return([]*entity.TontineVoucher{}, nil)
	participantRepo.EXPECT().FindByPosition(gomock.Any(), testGroup.ID, 5).Return(beneficiary, nil)
	voucherRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

	paymentRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 5).Return([]*entity.TontinePayment{donePay}, nil)
	paymentRepo.EXPECT().UpdateTontineCommissionStatus(gomock.Any(), donePay.ID, entity.CommissionStatusCollected, nil).Return(nil)

	groupRepo.EXPECT().CompleteIfCurrentCycle(gomock.Any(), testGroup.ID, 5).Return(true, nil)

	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_GroupNotActive_SkipCompletion(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	uc, paymentRepo, groupRepo, _, _, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)
	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testGroup.Status = entity.TontineStatusCompleted
	testShop := createTestShop()
	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)
	// ensureCycleSettled (returns early because !group.IsActive())
	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

func TestProcessTontineWebhookUsecase_VoucherCollision(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	uc, paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, txManager := newTontineWebhookUC(ctrl)
	mockTx := mockrepo.NewMockTx(ctrl)

	reference := "TONTINE:abc12345:1:xyz67890"
	pendingPayment := createTontinePayment("group-1", 1)
	testGroup := createTontineGroup(uuid.New().String(), 5)
	testShop := createTestShop()
	beneficiary := createTontineParticipant(testGroup.ID, 1)
	existingVoucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		GroupID:     testGroup.ID,
		CycleNumber: 1,
	}

	txManager.EXPECT().BeginTx(gomock.Any()).Return(mockTx, nil)
	mockTx.EXPECT().Rollback().Return(nil).AnyTimes()
	mockTx.EXPECT().Commit().Return(nil)
	paymentRepo.EXPECT().WithTX(mockTx).Return(paymentRepo)
	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), reference).Return(pendingPayment, nil)
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "group-1").Return(testGroup, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), gomock.Any()).Return(testShop, nil)
	paymentRepo.EXPECT().MarkDone(gomock.Any(), pendingPayment.ID, "txn-123").Return(nil)

	groupRepo.EXPECT().FindByID(gomock.Any(), testGroup.ID).Return(testGroup, nil)
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return(5, nil)

	// 1er check : aucun bon
	voucherRepo.EXPECT().
		FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).
		Return([]*entity.TontineVoucher{}, nil)

	participantRepo.EXPECT().FindByPosition(gomock.Any(), testGroup.ID, 1).Return(beneficiary, nil)

	// Create échoue (unique / course)
	voucherRepo.EXPECT().
		Create(gomock.Any(), gomock.Any()).
		Return(errors.New(`duplicate key value violates unique constraint "uq_tontine_vouchers_group_cycle"`))

	// 2e check : bon déjà créé par un concurrent
	voucherRepo.EXPECT().
		FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).
		Return([]*entity.TontineVoucher{existingVoucher}, nil)

	// recovery : mark commissions (pas de walletCreditor) + advance conditionnel
	paymentRepo.EXPECT().FindByGroupAndCycle(gomock.Any(), testGroup.ID, 1).Return([]*entity.TontinePayment{}, nil)
	groupRepo.EXPECT().AdvanceCycleIfCurrent(gomock.Any(), testGroup.ID, 1).Return(true, nil)

	err := uc.ExecuteWithAmount(context.Background(), reference, "txn-123", entity.PaymentStatusSuccess, 50000, "XOF")
	assert.NoError(t, err)
}

// ============================================================
// TESTS : PR-8 WEBHOOK RECOVERY & IDEMPOTENCE
// ============================================================

func TestProcessWebhookUsecase_IdempotentAlreadyProcessed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	db := mockrepo.NewMockDBExecutor(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)

	uc := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo, registry, txManager, db, shopRepo, nil, nil, nil, nil, nil,
	)
	ctx := context.Background()

	event := &payment.WebhookEvent{
		EventType:   "payment.success",
		ExternalID:  "ext-duplicate-123",
		ProviderRef: "prov-123",
		Status:      entity.PaymentStatusSuccess,
	}

	registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
	provider.EXPECT().ValidateWebhook(ctx, []byte("{}"), "sig").Return(event, nil)

	// Simule le cas où le webhook a déjà été traité par une autre instance
	// (rowsAffected = 0 déclenche ErrWebhookAlreadyProcessed dans recordWebhook)
	db.EXPECT().ExecContext(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&mockResult{rowsAffected: 0}, nil)

	err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")

	// Le usecase doit retourner l'erreur spécifique d'idempotence
	assert.Error(t, err)
	assert.True(t, errors.Is(err, paymentusecase.ErrWebhookAlreadyProcessed), "expected ErrWebhookAlreadyProcessed, got: %v", err)
}

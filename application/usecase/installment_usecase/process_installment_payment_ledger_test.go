package installmentusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type ledgerUoW struct {
	calls       int
	committed   bool
	commitCount int
}

func (f *ledgerUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	f.committed = false
	if err := fn(ctx); err != nil {
		return err
	}
	f.committed = true
	f.commitCount++
	return nil
}

type ledgerOrderInstallmentRepo struct {
	installments  []*entity.OrderInstallment
	markedPaidID  string
	markedPaidRef string
	markCalls     int
}

func (f *ledgerOrderInstallmentRepo) CreateBatch(_ context.Context, _ []*entity.OrderInstallment) error {
	return nil
}

func (f *ledgerOrderInstallmentRepo) GetByOrderID(_ context.Context, _ string) ([]*entity.OrderInstallment, error) {
	return f.installments, nil
}

func (f *ledgerOrderInstallmentRepo) MarkAsPaid(_ context.Context, id string, paymentRef string) error {
	f.markCalls++
	f.markedPaidID = id
	f.markedPaidRef = paymentRef
	return nil
}

func (f *ledgerOrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *ledgerOrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

func newLedgerOrderFixture(orderID, shopID string) *entity.Order {
	return &entity.Order{
		ID:     orderID,
		ShopID: shopID,
		Status: string(entity.OrderStatusPending),
	}
}

func TestProcessInstallmentPayment_RequireLedger_MissingRepo(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
	wallet := &entity.MerchantWallet{ShopID: shopUUID, BalanceCents: 0}

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &ledgerOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	uow := &ledgerUoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithRequireLedger(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newLedgerOrderFixture(orderID, shopUUID.String()), nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-LEDGER-MISSING-1",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "wallet transaction repository is required")
	assert.False(t, uow.committed)
	assert.Equal(t, 0, uow.commitCount)
}

func TestProcessInstallmentPayment_RecordsPrincipalCreditInLedger(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
	tranche2 := entity.NewOrderInstallment(orderID, 2, 5000, time.Now().UTC().Add(48*time.Hour))
	wallet := &entity.MerchantWallet{ShopID: shopUUID, BalanceCents: 0}

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	instRepo := &ledgerOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1, tranche2}}
	uow := &ledgerUoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithTxnRepo(txnRepo).WithRequireLedger(true)

	var recorded []*entity.WalletTransaction

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newLedgerOrderFixture(orderID, shopUUID.String()), nil).Times(2)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil).Times(2)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil).Times(2)
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, txn *entity.WalletTransaction) error {
		recorded = append(recorded, txn)
		return nil
	}).Times(2)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-LEDGER-1",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.NoError(t, err)

	err = uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  2,
		PaymentRef:  "PAY-LEDGER-2",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.NoError(t, err)

	require.Len(t, recorded, 2)
	assert.Equal(t, 2, uow.commitCount)

	assert.Equal(t, entity.WalletTxSaleCredit, recorded[0].TransactionType)
	assert.Equal(t, int64(5000), recorded[0].AmountCents)
	require.NotNil(t, recorded[0].ReferenceType)
	assert.Equal(t, "installment_payment", *recorded[0].ReferenceType)
	require.NotNil(t, recorded[0].ReferenceID)
	assert.Equal(t, tranche1.ID, *recorded[0].ReferenceID)
	assert.Equal(t, entity.WalletTxCompleted, recorded[0].Status)
	assert.Equal(t, int64(5000), recorded[0].BalanceAfterCents)

	assert.Equal(t, entity.WalletTxSaleCredit, recorded[1].TransactionType)
	assert.Equal(t, int64(5000), recorded[1].AmountCents)
	require.NotNil(t, recorded[1].ReferenceType)
	assert.Equal(t, "installment_payment", *recorded[1].ReferenceType)
	require.NotNil(t, recorded[1].ReferenceID)
	assert.Equal(t, tranche2.ID, *recorded[1].ReferenceID)
	assert.Equal(t, entity.WalletTxCompleted, recorded[1].Status)
	assert.Equal(t, int64(10000), recorded[1].BalanceAfterCents)

	var totalCredits int64
	for _, tx := range recorded {
		totalCredits += tx.AmountCents
	}
	assert.Equal(t, int64(10000), totalCredits)
	assert.Equal(t, totalCredits, wallet.BalanceCents)
}

func TestProcessInstallmentPayment_LedgerWriteFailureAborts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
	wallet := &entity.MerchantWallet{ShopID: shopUUID, BalanceCents: 0}

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	txnRepo := mockrepo.NewMockWalletTransactionRepository(ctrl)
	instRepo := &ledgerOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	uow := &ledgerUoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithTxnRepo(txnRepo).WithRequireLedger(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newLedgerOrderFixture(orderID, shopUUID.String()), nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)
	txnRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("ledger write failure"))

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-LEDGER-FAIL-1",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.False(t, uow.committed)
	assert.Equal(t, 0, uow.commitCount)
}

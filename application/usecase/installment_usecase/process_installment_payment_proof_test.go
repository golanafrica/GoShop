package installmentusecase_test

import (
	"context"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type proofUoW struct {
	calls int
}

func (f *proofUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	return fn(ctx)
}

type proofOrderInstallmentRepo struct {
	installments  []*entity.OrderInstallment
	markedPaidID  string
	markedPaidRef string
	markCalls     int
}

func (f *proofOrderInstallmentRepo) CreateBatch(_ context.Context, _ []*entity.OrderInstallment) error {
	return nil
}

func (f *proofOrderInstallmentRepo) GetByOrderID(_ context.Context, _ string) ([]*entity.OrderInstallment, error) {
	return f.installments, nil
}

func (f *proofOrderInstallmentRepo) MarkAsPaid(_ context.Context, id string, paymentRef string) error {
	f.markCalls++
	f.markedPaidID = id
	f.markedPaidRef = paymentRef
	return nil
}

func (f *proofOrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *proofOrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

type proofAllocationRepo struct {
	calls   int
	records []repository.InstallmentPaymentAllocation
	err     error
}

func (f *proofAllocationRepo) RecordAllocation(_ context.Context, alloc repository.InstallmentPaymentAllocation) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	f.records = append(f.records, alloc)
	return nil
}

var proofRefTypeInstallment = "installment"; func newProofOrderFixture(orderID, shopID string) *entity.Order {
	return &entity.Order{
		ID:     orderID,
		ShopID: shopID,
		Status: string(entity.OrderStatusPending),
	}
}

func TestProcessInstallmentPayment_ProofRequired_MissingRepos(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderID := uuid.New().String()
	tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	uow := &proofUoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newProofOrderFixture(orderID, shopUUID.String()), nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  1,
		PaymentRef:  "PAY-MISSING-1",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentPaymentProofRequired)
	assert.Equal(t, 0, instRepo.markCalls)
}

func TestProcessInstallmentPayment_ProofRequired_NonSuccessPayment(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	paymentID := uuid.New()
	providerRef := "PAY-PENDING-1"
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	allocRepo := &proofAllocationRepo{}
	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	uow := &proofUoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithPaymentRepo(paymentRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(&entity.Payment{
		ID:          paymentID,
		OrderID:     orderUUID,
		ShopID:      shopUUID,
		AmountCents: 5000,
		Currency:    "XOF",
		ProviderRef: &providerRef,
		Provider: entity.PaymentProvider("yenga_pay"), ReferenceType: &proofRefTypeInstallment, ReferenceID: &tranche1.ID, Status: entity.PaymentStatusPending,
	}, nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		PaymentID:   paymentID.String(),
		PaymentRef:  providerRef,
		AmountCents: 5000,
		Currency:    "XOF",
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentPaymentProofRequired)
	assert.Equal(t, 0, allocRepo.calls)
	assert.Equal(t, 0, instRepo.markCalls)
}

func TestProcessInstallmentPayment_ProofRequired_AmountOrRefMismatch(t *testing.T) {
	t.Run("amount mismatch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		shopUUID := uuid.New()
		orderUUID := uuid.New()
		paymentID := uuid.New()
		providerRef := "PAY-REF-1"
		tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		allocRepo := &proofAllocationRepo{}
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{}).WithPaymentRepo(paymentRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

		orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
		paymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(&entity.Payment{
			ID:          paymentID,
			OrderID:     orderUUID,
			ShopID:      shopUUID,
			AmountCents: 4000,
			Currency:    "XOF",
			ProviderRef: &providerRef,
			Provider: entity.PaymentProvider("yenga_pay"), ReferenceType: &proofRefTypeInstallment, ReferenceID: &tranche1.ID, Status: entity.PaymentStatusSuccess,
		}, nil)

		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderUUID.String(),
			TrancheNum:  1,
			PaymentID:   paymentID.String(),
			PaymentRef:  providerRef,
			AmountCents: 5000,
			Currency:    "XOF",
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, allocRepo.calls)
		assert.Equal(t, 0, instRepo.markCalls)
	})

	t.Run("provider_ref mismatch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		shopUUID := uuid.New()
		orderUUID := uuid.New()
		paymentID := uuid.New()
		actualRef := "PAY-REF-ACTUAL"
		tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
		allocRepo := &proofAllocationRepo{}
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{}).WithPaymentRepo(paymentRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

		orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
		paymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(&entity.Payment{
			ID:          paymentID,
			OrderID:     orderUUID,
			ShopID:      shopUUID,
			AmountCents: 5000,
			Currency:    "XOF",
			ProviderRef: &actualRef,
			Provider: entity.PaymentProvider("yenga_pay"), ReferenceType: &proofRefTypeInstallment, ReferenceID: &tranche1.ID, Status: entity.PaymentStatusSuccess,
		}, nil)

		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderUUID.String(),
			TrancheNum:  1,
			PaymentID:   paymentID.String(),
			PaymentRef:  "PAY-REF-DIFFERENT",
			AmountCents: 5000,
			Currency:    "XOF",
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, allocRepo.calls)
		assert.Equal(t, 0, instRepo.markCalls)
	})
}

func TestProcessInstallmentPayment_ProofRequired_ValidPaymentAllocatesAndCredits(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	paymentID := uuid.New()
	providerRef := "PAY-VALID-1"
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	allocRepo := &proofAllocationRepo{}
	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 0,
		HeldCents:    0,
	}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(&proofUoW{}).WithPaymentRepo(paymentRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(&entity.Payment{
		ID:          paymentID,
		OrderID:     orderUUID,
		ShopID:      shopUUID,
		AmountCents: 5000,
		Currency:    "XOF",
		ProviderRef: &providerRef,
		Provider: entity.PaymentProvider("yenga_pay"), ReferenceType: &proofRefTypeInstallment, ReferenceID: &tranche1.ID, Status: entity.PaymentStatusSuccess,
	}, nil)
	walletRepo.EXPECT().FindByShopIDForUpdate(gomock.Any(), shopUUID).Return(wallet, nil)
	walletRepo.EXPECT().Update(gomock.Any(), wallet).Return(nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		PaymentID:   paymentID.String(),
		PaymentRef:  providerRef,
		AmountCents: 5000,
		Currency:    "XOF",
		ShopID:      shopUUID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, allocRepo.calls)
	assert.Equal(t, 1, instRepo.markCalls)
	assert.Equal(t, tranche1.ID, instRepo.markedPaidID)
	assert.Equal(t, providerRef, instRepo.markedPaidRef)
	assert.Equal(t, int64(5000), wallet.BalanceCents)
	assert.Equal(t, int64(5000), wallet.HeldCents)
}

func TestProcessInstallmentPayment_ProofRequired_DuplicateAllocationConflict(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	paymentID := uuid.New()
	providerRef := "PAY-DUP-1"
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	allocRepo := &proofAllocationRepo{err: repository.ErrInstallmentPaymentConflict}
	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

	wallet := &entity.MerchantWallet{
		ShopID:       shopUUID,
		BalanceCents: 0,
		HeldCents:    0,
	}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(&proofUoW{}).WithPaymentRepo(paymentRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByID(gomock.Any(), paymentID).Return(&entity.Payment{
		ID:          paymentID,
		OrderID:     orderUUID,
		ShopID:      shopUUID,
		AmountCents: 5000,
		Currency:    "XOF",
		ProviderRef: &providerRef,
		Provider: entity.PaymentProvider("yenga_pay"), ReferenceType: &proofRefTypeInstallment, ReferenceID: &tranche1.ID, Status: entity.PaymentStatusSuccess,
	}, nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		PaymentID:   paymentID.String(),
		PaymentRef:  providerRef,
		AmountCents: 5000,
		Currency:    "XOF",
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
	assert.Equal(t, 1, allocRepo.calls)
	assert.Equal(t, 0, instRepo.markCalls)
	assert.Equal(t, int64(0), wallet.BalanceCents)
	assert.Equal(t, int64(0), wallet.HeldCents)
}

func TestProcessInstallmentPayment_StrictIdempotency(t *testing.T) {
	t.Run("same ref and amount is idempotent", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		shopUUID := uuid.New()
		orderID := uuid.New().String()
		paidRef := "PAY-IDEMP-1"
		tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
		tranche1.MarkPaid(paidRef)

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{})

		orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newProofOrderFixture(orderID, shopUUID.String()), nil)

		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderID,
			TrancheNum:  1,
			PaymentRef:  paidRef,
			AmountCents: 5000,
			ShopID:      shopUUID.String(),
		})
		require.NoError(t, err)
		assert.Equal(t, 0, instRepo.markCalls)
	})

	t.Run("different ref returns conflict", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		shopUUID := uuid.New()
		orderID := uuid.New().String()
		paidRef := "PAY-IDEMP-1"
		tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
		tranche1.MarkPaid(paidRef)

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{})

		orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newProofOrderFixture(orderID, shopUUID.String()), nil)

		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderID,
			TrancheNum:  1,
			PaymentRef:  "PAY-IDEMP-OTHER",
			AmountCents: 5000,
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, instRepo.markCalls)
	})

	t.Run("different amount returns conflict", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		shopUUID := uuid.New()
		orderID := uuid.New().String()
		paidRef := "PAY-IDEMP-1"
		tranche1 := entity.NewOrderInstallment(orderID, 1, 5000, time.Now().UTC().Add(24*time.Hour))
		tranche1.MarkPaid(paidRef)

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}

		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{})

		orderRepo.EXPECT().FindByID(gomock.Any(), orderID).Return(newProofOrderFixture(orderID, shopUUID.String()), nil)

		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderID,
			TrancheNum:  1,
			PaymentRef:  paidRef,
			AmountCents: 6000,
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, instRepo.markCalls)
	})
}

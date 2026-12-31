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

type v624LockingPaymentRepo struct {
	repository.PaymentRepository
	payment             *entity.Payment
	findByIDCalls       int
	findForUpdateCalls  int
	findForUpdateTarget uuid.UUID
}

func (f *v624LockingPaymentRepo) WithTX(_ repository.Tx) repository.PaymentRepository { return f }

func (f *v624LockingPaymentRepo) FindByID(_ context.Context, _ uuid.UUID) (*entity.Payment, error) {
	f.findByIDCalls++
	return f.payment, nil
}

func (f *v624LockingPaymentRepo) FindByIDForUpdate(_ context.Context, id uuid.UUID) (*entity.Payment, error) {
	f.findForUpdateCalls++
	f.findForUpdateTarget = id
	return f.payment, nil
}

type v624AllocationRepo struct {
	proofAllocationRepo
	existing *repository.InstallmentPaymentAllocation
}

func (f *v624AllocationRepo) GetByInstallmentID(_ context.Context, _ uuid.UUID) (*repository.InstallmentPaymentAllocation, error) {
	return f.existing, nil
}

func TestProcessInstallmentPayment_V624_ReferenceQualificationAndProvider(t *testing.T) {
	orderRefType := "order"
	otherInstID := uuid.New().String()

	tests := []struct {
		name      string
		provider  entity.PaymentProvider
		refType   *string
		refID     func(trancheID string) *string
		wantError error
	}{
		{
			name:      "nil reference_type rejected",
			provider:  entity.PaymentProvider("yenga_pay"),
			refType:   nil,
			refID:     func(id string) *string { return &id },
			wantError: repository.ErrInstallmentPaymentProofRequired,
		},
		{
			name:      "order reference_type rejected",
			provider:  entity.PaymentProvider("yenga_pay"),
			refType:   &orderRefType,
			refID:     func(id string) *string { return &id },
			wantError: repository.ErrInstallmentPaymentProofRequired,
		},
		{
			name:      "mismatched reference_id rejected",
			provider:  entity.PaymentProvider("yenga_pay"),
			refType:   &proofRefTypeInstallment,
			refID:     func(_ string) *string { return &otherInstID },
			wantError: repository.ErrInstallmentPaymentConflict,
		},
		{
			name:      "cash provider rejected",
			provider:  entity.PaymentProvider("cash"),
			refType:   &proofRefTypeInstallment,
			refID:     func(id string) *string { return &id },
			wantError: repository.ErrInstallmentPaymentProofRequired,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			shopUUID := uuid.New()
			orderUUID := uuid.New()
			paymentID := uuid.New()
			providerRef := "PAY-V624-REF"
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
				ID:            paymentID,
				OrderID:       orderUUID,
				ShopID:        shopUUID,
				AmountCents:   5000,
				Currency:      "XOF",
				Provider:      tc.provider,
				ProviderRef:   &providerRef,
				ReferenceType: tc.refType,
				ReferenceID:   tc.refID(tranche1.ID),
				Status:        entity.PaymentStatusSuccess,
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
			assert.ErrorIs(t, err, tc.wantError)
			assert.Equal(t, 0, allocRepo.calls)
			assert.Equal(t, 0, instRepo.markCalls)
		})
	}
}

func TestProcessInstallmentPayment_V624_UsesFindByIDForUpdateWhenSupported(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	paymentID := uuid.New()
	providerRef := "PAY-V624-LOCK"
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	basePaymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	lockingRepo := &v624LockingPaymentRepo{
		PaymentRepository: basePaymentRepo,
		payment: &entity.Payment{
			ID:            paymentID,
			OrderID:       orderUUID,
			ShopID:        shopUUID,
			AmountCents:   5000,
			Currency:      "XOF",
			Provider:      entity.PaymentProvider("yenga_pay"),
			ProviderRef:   &providerRef,
			ReferenceType: &proofRefTypeInstallment,
			ReferenceID:   &tranche1.ID,
			Status:        entity.PaymentStatusSuccess,
		},
	}
	allocRepo := &proofAllocationRepo{}
	instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	wallet := &entity.MerchantWallet{ShopID: shopUUID}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(&proofUoW{}).WithPaymentRepo(lockingRepo).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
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
	assert.Equal(t, 1, lockingRepo.findForUpdateCalls)
	assert.Equal(t, paymentID, lockingRepo.findForUpdateTarget)
	assert.Equal(t, 0, lockingRepo.findByIDCalls)
	assert.Equal(t, 1, allocRepo.calls)
}

func TestProcessInstallmentPayment_V624_PaidTrancheAllocationIdempotency(t *testing.T) {
	shopUUID := uuid.New()
	orderUUID := uuid.New()
	paidPaymentID := uuid.New()
	otherPaymentID := uuid.New()
	paidRef := "PAY-V624-IDEMP"

	newSetup := func(t *testing.T) (*installmentusecase.ProcessInstallmentPaymentUsecase, *proofOrderInstallmentRepo, *entity.OrderInstallment) {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))
		tranche1.MarkPaid(paidRef)
		instUUID, err := uuid.Parse(tranche1.ID)
		require.NoError(t, err)

		orderRepo := mockrepo.NewMockOrderRepository(ctrl)
		walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
		instRepo := &proofOrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
		allocRepo := &v624AllocationRepo{
			existing: &repository.InstallmentPaymentAllocation{
				InstallmentID: instUUID,
				OrderID:       orderUUID,
				ShopID:        shopUUID,
				PaymentID:     paidPaymentID,
				Provider:      "yenga_pay",
				ProviderRef:   paidRef,
				AmountCents:   5000,
				Currency:      "XOF",
			},
		}

		orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(newProofOrderFixture(orderUUID.String(), shopUUID.String()), nil)
		uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
			nil, instRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(&proofUoW{}).WithAllocationRepo(allocRepo)
		return uc, instRepo, tranche1
	}

	t.Run("matching allocation is idempotent", func(t *testing.T) {
		uc, instRepo, _ := newSetup(t)
		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderUUID.String(),
			TrancheNum:  1,
			PaymentID:   paidPaymentID.String(),
			Provider:    "yenga_pay",
			PaymentRef:  paidRef,
			AmountCents: 5000,
			ShopID:      shopUUID.String(),
		})
		require.NoError(t, err)
		assert.Equal(t, 0, instRepo.markCalls)
	})

	t.Run("different PaymentID returns conflict", func(t *testing.T) {
		uc, instRepo, _ := newSetup(t)
		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderUUID.String(),
			TrancheNum:  1,
			PaymentID:   otherPaymentID.String(),
			Provider:    "yenga_pay",
			PaymentRef:  paidRef,
			AmountCents: 5000,
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, instRepo.markCalls)
	})

	t.Run("different Provider returns conflict", func(t *testing.T) {
		uc, instRepo, _ := newSetup(t)
		err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
			OrderID:     orderUUID.String(),
			TrancheNum:  1,
			PaymentID:   paidPaymentID.String(),
			Provider:    "orange_money",
			PaymentRef:  paidRef,
			AmountCents: 5000,
			ShopID:      shopUUID.String(),
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, repository.ErrInstallmentPaymentConflict)
		assert.Equal(t, 0, instRepo.markCalls)
	})
}

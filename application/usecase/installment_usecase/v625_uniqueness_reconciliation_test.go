package installmentusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type v625UoW struct {
	calls int
}

func (f *v625UoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	return fn(ctx)
}

type v625OrderInstallmentRepo struct {
	installments []*entity.OrderInstallment
}

func (f *v625OrderInstallmentRepo) CreateBatch(_ context.Context, _ []*entity.OrderInstallment) error {
	return nil
}

func (f *v625OrderInstallmentRepo) GetByOrderID(_ context.Context, _ string) ([]*entity.OrderInstallment, error) {
	return f.installments, nil
}

func (f *v625OrderInstallmentRepo) MarkAsPaid(_ context.Context, _ string, _ string) error {
	return nil
}

func (f *v625OrderInstallmentRepo) GetOverdueInstallments(_ context.Context) ([]*entity.OrderInstallment, error) {
	return nil, nil
}

func (f *v625OrderInstallmentRepo) MarkAsOverdue(_ context.Context, _ string) error {
	return nil
}

type v625AllocationRepo struct {
	getCalls int
	alloc    *repository.InstallmentPaymentAllocation
	getErr   error
}

func (f *v625AllocationRepo) RecordAllocation(_ context.Context, _ repository.InstallmentPaymentAllocation) error {
	return nil
}

func (f *v625AllocationRepo) GetByInstallmentID(_ context.Context, _ uuid.UUID) (*repository.InstallmentPaymentAllocation, error) {
	f.getCalls++
	return f.alloc, f.getErr
}

type v625Reconciler struct {
	payments []*entity.Payment
	err      error
}

func (f *v625Reconciler) FindUnallocatedSucceededPayments(_ context.Context, _ int) ([]*entity.Payment, error) {
	return f.payments, f.err
}

type v625Executor struct {
	calls int
	reqs  []installmentusecase.ProcessPaymentRequest
	err   error
}

func (f *v625Executor) Execute(_ context.Context, req installmentusecase.ProcessPaymentRequest) error {
	f.calls++
	f.reqs = append(f.reqs, req)
	return f.err
}

func v625OrderFixture(orderID, shopID string) *entity.Order {
	return &entity.Order{
		ID:     orderID,
		ShopID: shopID,
		Status: string(entity.OrderStatusPending),
	}
}

func TestV625InitiateInstallmentPayment_DuplicateKeyReturnsInProgress(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))

	instRepo := &v625OrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(v625OrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return(nil, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("ERROR: duplicate key value violates unique constraint \"uq_payments_one_active_installment\" (SQLSTATE 23505)"))
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).Times(0)

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shopUUID.String(),
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		Provider:    entity.ProviderOrangeMoney,
		PhoneNumber: "70000001",
	})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, installmentusecase.ErrInstallmentPaymentInProgress)
}

func TestV625InitiateInstallmentPayment_InitUnknownPersistsReconciliationRequired(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 7500, time.Now().UTC().Add(24*time.Hour))

	instRepo := &v625OrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)

	uc := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		instRepo, orderRepo, paymentRepo, registry, nil,
	)

	initUnknownErr := &payment.ErrPaymentInitUnknown{
		HTTPStatus: 504,
		Cause:      errors.New("gateway timeout"),
	}

	var updated *entity.Payment

	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderOrangeMoney).Return(provider, nil)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(v625OrderFixture(orderUUID.String(), shopUUID.String()), nil)
	paymentRepo.EXPECT().FindByOrderID(gomock.Any(), orderUUID).Return(nil, nil)
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).Return(nil, initUnknownErr)
	paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *entity.Payment) error {
		updated = p
		return nil
	})

	resp, err := uc.Execute(context.Background(), installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shopUUID.String(),
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		Provider:    entity.ProviderOrangeMoney,
		PhoneNumber: "70000001",
	})
	require.Error(t, err)
	assert.Nil(t, resp)

	var gotUnknown *payment.ErrPaymentInitUnknown
	assert.ErrorAs(t, err, &gotUnknown)

	require.NotNil(t, updated)
	assert.NotEqual(t, entity.PaymentStatusFailed, updated.Status)
	require.NotNil(t, updated.Metadata)
	assert.Equal(t, true, updated.Metadata["reconciliation_required"])
}

func TestV625ReconcileInstallmentPayments_Execute(t *testing.T) {
	t.Run("with tranche_num in metadata", func(t *testing.T) {
		shopUUID := uuid.New()
		orderUUID := uuid.New()
		paymentID := uuid.New()
		providerRef := "PROV-REF-V625-1"

		p := &entity.Payment{
			ID:          paymentID,
			ShopID:      shopUUID,
			OrderID:     orderUUID,
			Provider:    entity.ProviderOrangeMoney,
			ProviderRef: &providerRef,
			AmountCents: 4000,
			Currency:    entity.CurrencyXOF,
			Status:      entity.PaymentStatusSuccess,
			Metadata: map[string]interface{}{
				"tranche_num": 2,
			},
		}

		reconciler := &v625Reconciler{payments: []*entity.Payment{p}}
		exec := &v625Executor{}
		uc := installmentusecase.NewReconcileInstallmentPaymentsUsecase(reconciler, nil, exec)

		summary, err := uc.Execute(context.Background(), 10)
		require.NoError(t, err)
		require.NotNil(t, summary)
		assert.Equal(t, 1, summary.Checked)
		assert.Equal(t, 1, summary.Reconciled)
		assert.Equal(t, 0, summary.Failed)
		assert.Empty(t, summary.Errors)

		require.Equal(t, 1, exec.calls)
		assert.Equal(t, shopUUID.String(), exec.reqs[0].ShopID)
		assert.Equal(t, orderUUID.String(), exec.reqs[0].OrderID)
		assert.Equal(t, 2, exec.reqs[0].TrancheNum)
		assert.Equal(t, paymentID.String(), exec.reqs[0].PaymentID)
		assert.Equal(t, providerRef, exec.reqs[0].PaymentRef)
		assert.Equal(t, int64(4000), exec.reqs[0].AmountCents)
	})

	t.Run("fallback via ReferenceID in installmentRepo.GetByOrderID", func(t *testing.T) {
		shopUUID := uuid.New()
		orderUUID := uuid.New()
		paymentID := uuid.New()
		providerRef := "PROV-REF-V625-2"

		tranche3 := entity.NewOrderInstallment(orderUUID.String(), 3, 6000, time.Now().UTC().Add(72*time.Hour))
		refID := tranche3.ID

		p := &entity.Payment{
			ID:          paymentID,
			ShopID:      shopUUID,
			OrderID:     orderUUID,
			Provider:    entity.ProviderOrangeMoney,
			ProviderRef: &providerRef,
			ReferenceID: &refID,
			AmountCents: 6000,
			Currency:    entity.CurrencyXOF,
			Status:      entity.PaymentStatusSuccess,
			Metadata:    map[string]interface{}{},
		}

		reconciler := &v625Reconciler{payments: []*entity.Payment{p}}
		instRepo := &v625OrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche3}}
		exec := &v625Executor{}
		uc := installmentusecase.NewReconcileInstallmentPaymentsUsecase(reconciler, instRepo, exec)

		summary, err := uc.Execute(context.Background(), 10)
		require.NoError(t, err)
		require.NotNil(t, summary)
		assert.Equal(t, 1, summary.Checked)
		assert.Equal(t, 1, summary.Reconciled)
		assert.Equal(t, 0, summary.Failed)
		assert.Empty(t, summary.Errors)

		require.Equal(t, 1, exec.calls)
		assert.Equal(t, shopUUID.String(), exec.reqs[0].ShopID)
		assert.Equal(t, orderUUID.String(), exec.reqs[0].OrderID)
		assert.Equal(t, 3, exec.reqs[0].TrancheNum)
		assert.Equal(t, paymentID.String(), exec.reqs[0].PaymentID)
		assert.Equal(t, providerRef, exec.reqs[0].PaymentRef)
		assert.Equal(t, int64(6000), exec.reqs[0].AmountCents)
	})
}

func TestV625ProcessInstallmentPayment_PaidTrancheWithoutAllocationRequiresProof(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shopUUID := uuid.New()
	orderUUID := uuid.New()
	tranche1 := entity.NewOrderInstallment(orderUUID.String(), 1, 5000, time.Now().UTC().Add(24*time.Hour))
	tranche1.MarkPaid("PAID-REF-V625")

	instRepo := &v625OrderInstallmentRepo{installments: []*entity.OrderInstallment{tranche1}}
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	walletRepo := mockrepo.NewMockMerchantWalletRepository(ctrl)
	allocRepo := &v625AllocationRepo{alloc: nil, getErr: nil}
	uow := &v625UoW{}

	uc := installmentusecase.NewProcessInstallmentPaymentUsecase(
		nil, instRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(uow).WithAllocationRepo(allocRepo).WithRequirePaymentProof(true)

	orderRepo.EXPECT().FindByID(gomock.Any(), orderUUID.String()).Return(v625OrderFixture(orderUUID.String(), shopUUID.String()), nil)

	err := uc.Execute(context.Background(), installmentusecase.ProcessPaymentRequest{
		OrderID:     orderUUID.String(),
		TrancheNum:  1,
		PaymentRef:  "PAID-REF-V625",
		AmountCents: 5000,
		ShopID:      shopUUID.String(),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, repository.ErrInstallmentPaymentProofRequired)
	assert.Equal(t, 1, allocRepo.getCalls)
}

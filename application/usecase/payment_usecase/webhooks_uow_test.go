package paymentusecase_test

import (
	"context"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type webhookTxCtxKey struct{}

type fakeWebhookUnitOfWork struct {
	txVal    string
	calls    int
	inTx     bool
	finished bool
}

func (f *fakeWebhookUnitOfWork) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	f.inTx = true
	f.finished = false
	txCtx := context.WithValue(ctx, webhookTxCtxKey{}, f.txVal)
	err := fn(txCtx)
	f.inTx = false
	f.finished = true
	return err
}

func TestProcessWebhook_WithUnitOfWork_PropagatesTxCtxAndConfirmsOrderPostCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	db := mockrepo.NewMockDBExecutor(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	escrowRepo := mockrepo.NewMockEscrowAccountRepository(ctrl)
	orderRepo := mockrepo.NewMockOrderRepository(ctrl)
	uow := &fakeWebhookUnitOfWork{txVal: "tx-payment-webhook"}

	uc := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo, registry, nil, db, shopRepo, nil, nil, nil, escrowRepo, orderRepo,
	).WithUnitOfWork(uow)

	ctx := context.Background()
	shop := createTestShopPayment()
	orderID := uuid.New()
	provRef := "prov-uow-1"
	paymentEntity := &entity.Payment{
		ID:          uuid.New(),
		ShopID:      shop.ID,
		OrderID:     orderID,
		Provider:    entity.ProviderOrangeMoney,
		ProviderRef: &provRef,
		AmountCents: 10000,
		Currency:    entity.CurrencyXOF,
		Status:      entity.PaymentStatusProcessing,
	}

	event := &payment.WebhookEvent{
		EventType:   "payment.success",
		ExternalID:  "ext-uow-1",
		ProviderRef: provRef,
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 10000,
	}

	registry.EXPECT().Get(entity.ProviderOrangeMoney).Return(provider, nil)
	provider.EXPECT().ValidateWebhook(ctx, []byte("{}"), "sig").Return(event, nil)
	expectDBExecAny(db)
	paymentRepo.EXPECT().FindByProviderRef(gomock.Any(), entity.ProviderOrangeMoney, provRef).Return(paymentEntity, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shop.ID).Return(shop, nil)

	paymentRepo.EXPECT().FindByProviderRefForUpdate(gomock.Any(), entity.ProviderOrangeMoney, provRef).
		DoAndReturn(func(gotCtx context.Context, _ entity.PaymentProvider, _ string) (*entity.Payment, error) {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-payment-webhook", gotCtx.Value(webhookTxCtxKey{}))
			return paymentEntity, nil
		})
	escrowRepo.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, _ *entity.EscrowAccount) error {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-payment-webhook", gotCtx.Value(webhookTxCtxKey{}))
			return nil
		})
	paymentRepo.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(gotCtx context.Context, p *entity.Payment) error {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-payment-webhook", gotCtx.Value(webhookTxCtxKey{}))
			assert.Equal(t, true, p.Metadata["escrow_created"])
			return nil
		})

	order := createTestOrderWithItems(orderID.String(), 10000)
	order.Status = string(entity.OrderStatusConfirmed)
	orderRepo.EXPECT().FindByID(gomock.Any(), orderID.String()).
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.Order, error) {
			assert.True(t, uow.finished, "ensureOrderConfirmed must run post-commit")
			assert.False(t, uow.inTx)
			assert.Nil(t, gotCtx.Value(webhookTxCtxKey{}), "ensureOrderConfirmed must run outside txCtx")
			return order, nil
		})

	err := uc.Execute(ctx, entity.ProviderOrangeMoney, []byte("{}"), "sig")
	require.NoError(t, err)
	assert.Equal(t, 1, uow.calls)
}

func TestProcessTontineWebhook_WithUnitOfWork_PropagatesTxCtxToMarkDone(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	uow := &fakeWebhookUnitOfWork{txVal: "tx-tontine-markdone"}

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, nil, nil, nil,
	).WithUnitOfWork(uow)

	shopID := uuid.New()
	ref := "TONTINE:12345678:1:abcdef12"
	p := &entity.TontinePayment{
		ID:          "tp-uow-1",
		GroupID:     "grp-uow-1",
		CycleNumber: 1,
		AmountCents: 10000,
		Status:      entity.TontinePaymentProcessing,
	}
	grp := &entity.TontineGroup{
		ID:          "grp-uow-1",
		ShopID:      shopID.String(),
		Status:      entity.TontineStatusActive,
		TotalCycles: 2,
	}
	shop := &entity.Shop{ID: shopID, Slug: "shop-test"}

	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), ref).
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.TontinePayment, error) {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-tontine-markdone", gotCtx.Value(webhookTxCtxKey{}))
			return p, nil
		})
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "grp-uow-1").
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.TontineGroup, error) {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-tontine-markdone", gotCtx.Value(webhookTxCtxKey{}))
			return grp, nil
		})
	shopRepo.EXPECT().FindByID(gomock.Any(), shopID).
		DoAndReturn(func(gotCtx context.Context, _ uuid.UUID) (*entity.Shop, error) {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-tontine-markdone", gotCtx.Value(webhookTxCtxKey{}))
			return shop, nil
		})
	paymentRepo.EXPECT().MarkDone(gomock.Any(), p.ID, "txn-uow-1").
		DoAndReturn(func(gotCtx context.Context, _, _ string) error {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-tontine-markdone", gotCtx.Value(webhookTxCtxKey{}))
			return nil
		})

	groupRepo.EXPECT().FindByID(gomock.Any(), "grp-uow-1").
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.TontineGroup, error) {
			assert.True(t, uow.finished)
			assert.Nil(t, gotCtx.Value(webhookTxCtxKey{}))
			return grp, nil
		})
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), "grp-uow-1", 1).
		DoAndReturn(func(gotCtx context.Context, _ string, _ int) (int, error) {
			assert.True(t, uow.finished)
			assert.Nil(t, gotCtx.Value(webhookTxCtxKey{}))
			return 1, nil
		})

	err := uc.ExecuteWithAmount(context.Background(), ref, "txn-uow-1", entity.PaymentStatusSuccess, 10000, "XOF")
	require.NoError(t, err)
	assert.Equal(t, 1, uow.calls)
}

func TestProcessTontineWebhook_WithUnitOfWork_AlreadyDone_EnsureCycleSettledPostCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	voucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	shopRepo := mockrepo.NewMockShopRepository(ctrl)
	uow := &fakeWebhookUnitOfWork{txVal: "tx-tontine-already-done"}

	uc := paymentusecase.NewProcessTontineWebhookUsecase(
		paymentRepo, groupRepo, participantRepo, voucherRepo, shopRepo, nil, nil, nil,
	).WithUnitOfWork(uow)

	shopID := uuid.New()
	ref := "TONTINE:12345678:1:abcdef99"
	p := &entity.TontinePayment{
		ID:          "tp-done-1",
		GroupID:     "grp-done-1",
		CycleNumber: 1,
		AmountCents: 10000,
		Status:      entity.TontinePaymentDone,
	}
	grp := &entity.TontineGroup{
		ID:          "grp-done-1",
		ShopID:      shopID.String(),
		Status:      entity.TontineStatusActive,
		TotalCycles: 2,
	}
	shop := &entity.Shop{ID: shopID, Slug: "shop-test"}

	paymentRepo.EXPECT().FindByReferenceUnscopedForUpdate(gomock.Any(), ref).
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.TontinePayment, error) {
			assert.True(t, uow.inTx)
			assert.Equal(t, "tx-tontine-already-done", gotCtx.Value(webhookTxCtxKey{}))
			return p, nil
		})
	groupRepo.EXPECT().FindByIDUnscoped(gomock.Any(), "grp-done-1").Return(grp, nil)
	shopRepo.EXPECT().FindByID(gomock.Any(), shopID).Return(shop, nil)

	groupRepo.EXPECT().FindByID(gomock.Any(), "grp-done-1").
		DoAndReturn(func(gotCtx context.Context, _ string) (*entity.TontineGroup, error) {
			assert.True(t, uow.finished, "tx must finish before ensureCycleSettled")
			assert.False(t, uow.inTx)
			assert.Nil(t, gotCtx.Value(webhookTxCtxKey{}), "ensureCycleSettled must run outside txCtx")
			return grp, nil
		})
	paymentRepo.EXPECT().CountDoneByGroupAndCycle(gomock.Any(), "grp-done-1", 1).
		DoAndReturn(func(gotCtx context.Context, _ string, _ int) (int, error) {
			assert.True(t, uow.finished)
			assert.Nil(t, gotCtx.Value(webhookTxCtxKey{}))
			return 1, nil
		})

	err := uc.ExecuteWithAmount(context.Background(), ref, "txn-done-1", entity.PaymentStatusSuccess, 10000, "XOF")
	require.NoError(t, err)
	assert.Equal(t, 1, uow.calls)
}

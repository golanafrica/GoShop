package paymentusecase_test

import (
	"context"
	"errors"
	"testing"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRefundRequest_DurableIntentOnly(t *testing.T) {
	repo, registry, manager, _ := setupRefundTest(t)
	uc := paymentusecase.NewRefundPaymentUsecase(repo, registry, manager)
	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)
	p := createPartiallyRefundedPayment(shop.ID, 50000, 10000)
	req := createValidRefundRequest(p.ID.String())
	repo.EXPECT().FindByID(ctx, p.ID).Return(p, nil)
	repo.EXPECT().FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey).Return(nil, nil)
	var id uuid.UUID
	repo.EXPECT().CreatePaymentRefund(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, row *entity.PaymentRefund) error {
		require.Equal(t, entity.PaymentRefundRequested, row.Status)
		require.Equal(t, int64(40000), row.AmountCents)
		require.True(t, row.RequestedFull)
		require.Equal(t, shop.ID, row.ShopID)
		require.Equal(t, p.ID, row.PaymentID)
		id = row.ID
		return nil
	})
	// No provider, AddRefundAmount, reversal, metadata or completion call is expected.
	resp, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	require.Equal(t, id.String(), resp.RefundRequestID)
	require.Equal(t, entity.PaymentRefundRequested, resp.RefundRequestStatus)
	require.Equal(t, entity.PaymentStatusPartiallyRefunded, resp.Status)
	require.Equal(t, int64(10000), p.RefundedAmountCents)
}

func TestRefundRequest_ReplayAndConflict(t *testing.T) {
	for _, tc := range []struct {
		name string
		amount int64
		status entity.PaymentRefundStatus
		reason string
		wantConflict bool
	}{
		{name: "full replay", status: entity.PaymentRefundRequested, reason: "Customer request"},
		{name: "explicit amount cannot replace full intent", amount: 50000, status: entity.PaymentRefundRequested, reason: "Customer request", wantConflict: true},
		{name: "changed reason", status: entity.PaymentRefundRequested, reason: "other", wantConflict: true},
		{name: "legacy uncertain", status: entity.PaymentRefundReconciliationRequired, reason: "Customer request", wantConflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, registry, manager, _ := setupRefundTest(t)
			uc := paymentusecase.NewRefundPaymentUsecase(repo, registry, manager)
			ctx := createTestContextForPayment()
			shop, err := tenant.FromContext(ctx)
			require.NoError(t, err)
			p := createSuccessfulPayment(shop.ID, 50000)
			req := createValidRefundRequest(p.ID.String())
			req.AmountCents = tc.amount
			row := &entity.PaymentRefund{
				ID: uuid.New(), ShopID: shop.ID, PaymentID: p.ID,
				Status: tc.status, AmountCents: 50000, RequestedFull: true, Reason: tc.reason,
			}
			repo.EXPECT().FindByID(ctx, p.ID).Return(p, nil)
			repo.EXPECT().FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey).Return(row, nil)
			resp, err := uc.Execute(ctx, req)
			if tc.wantConflict {
				require.ErrorIs(t, err, repository.ErrRefundRequestConflict)
				require.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			require.Equal(t, row.ID.String(), resp.RefundRequestID)
		})
	}
}

func TestRefundRequest_ConcurrentSameKeyReturnsWinner(t *testing.T) {
	repo, registry, manager, _ := setupRefundTest(t)
	uc := paymentusecase.NewRefundPaymentUsecase(repo, registry, manager)
	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)
	p := createSuccessfulPayment(shop.ID, 50000)
	req := createValidRefundRequest(p.ID.String())
	row := &entity.PaymentRefund{
		ID: uuid.New(), ShopID: shop.ID, PaymentID: p.ID, AmountCents: 50000,
		Status: entity.PaymentRefundRequested, RequestedFull: true, Reason: req.Reason,
	}
	repo.EXPECT().FindByID(ctx, p.ID).Return(p, nil)
	gomock.InOrder(
		repo.EXPECT().FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey).Return(nil, nil),
		repo.EXPECT().CreatePaymentRefund(ctx, gomock.Any()).Return(repository.ErrRefundRequestConflict),
		repo.EXPECT().FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey).Return(row, nil),
	)
	resp, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	require.Equal(t, row.ID.String(), resp.RefundRequestID)
}

func TestRefundRequest_FailedCommitDoesNotReportAcceptance(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := mockrepo.NewMockPaymentRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	manager := mockrepo.NewMockTxManager(ctrl)
	tx := mockrepo.NewMockTx(ctrl)
	uc := paymentusecase.NewRefundPaymentUsecase(repo, registry, manager)
	ctx := createTestContextForPayment()
	shop, err := tenant.FromContext(ctx)
	require.NoError(t, err)
	p := createSuccessfulPayment(shop.ID, 50000)
	req := createValidRefundRequest(p.ID.String())
	repo.EXPECT().FindByID(ctx, p.ID).Return(p, nil)
	manager.EXPECT().BeginTx(ctx).Return(tx, nil)
	repo.EXPECT().WithTX(tx).Return(repo)
	repo.EXPECT().FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey).Return(nil, nil)
	repo.EXPECT().CreatePaymentRefund(ctx, gomock.Any()).Return(nil)
	tx.EXPECT().Commit().Return(errors.New("commit uncertain"))
	tx.EXPECT().Rollback().Return(nil)
	resp, err := uc.Execute(ctx, req)
	require.ErrorContains(t, err, "commit uncertain")
	require.Nil(t, resp)
}

func TestRefundRequest_OwnerCapabilityRequiredBeforePaymentLookup(t *testing.T) {
	repo, registry, manager, _ := setupRefundTest(t)
	uc := paymentusecase.NewRefundPaymentUsecase(repo, registry, manager)
	ctx := createTestContextForPayment()
	req := createValidRefundRequest(uuid.NewString())
	resp, err := uc.ExecuteByOwner(ctx, req, uuid.Nil)
	require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
	require.Nil(t, resp)
	// The base mock has no owner authorization capability. No lookup or
	// mutation may happen, even if a tenant is present.
	resp, err = uc.ExecuteByOwner(ctx, req, uuid.New())
	require.ErrorContains(t, err, "refund request owner authorization unavailable")
	require.Nil(t, resp)
}

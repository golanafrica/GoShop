package disputeusecase

import (
	"context"
	"errors"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCustomerWinsNeverCallsUnverifiedRefund(t *testing.T) {
	// No financial or database dependencies: rejection must occur before any
	// side effect, including any provider cash-out attempt.
	uc := NewResolveDisputeUsecase(nil, nil, nil, nil, nil, nil, nil)
	result, err := uc.Execute(context.Background(), &ResolveDisputeRequest{DisputeID: uuid.New(), Resolution: "customer_wins"})
	require.ErrorIs(t, err, ErrDisputeRefundRequiresVerification)
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)
	require.Nil(t, result)
}

type disputeAdjudicationReadRepo struct {
	repository.PaymentRepository
	repository.RefundDisputeAdjudicationRepository
	active bool
	err    error
}

func (r *disputeAdjudicationReadRepo) HasActiveRefundDisputeAdjudication(context.Context, uuid.UUID) (bool, error) {
	return r.active, r.err
}

func (r *disputeAdjudicationReadRepo) WithTX(repository.Tx) repository.PaymentRepository {
	return r
}

func TestMerchantWinsRejectsActiveAdjudicationBeforeRelease(t *testing.T) {
	ctrl := gomock.NewController(t)
	disputes := mockrepo.NewMockDisputeRepository(ctrl)
	ctx := context.Background()
	dispute := &entity.Dispute{ID: uuid.New(), Status: entity.DisputeStatusUnderReview}
	disputes.EXPECT().FindByID(ctx, dispute.ID).Return(dispute, nil)
	uc := NewResolveDisputeUsecase(disputes, nil, nil, nil, nil, nil, &disputeAdjudicationReadRepo{active: true})
	result, err := uc.Execute(ctx, &ResolveDisputeRequest{DisputeID: dispute.ID, Resolution: "merchant_wins"})
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)
	require.Nil(t, result)
}

type disputeCreditFunc func(context.Context, repository.Tx, *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error)

func (f disputeCreditFunc) ProcessCreditWithinTx(ctx context.Context, tx repository.Tx, req *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error) {
	return f(ctx, tx, req)
}

func TestMerchantWinsUsesCanonicalCreditInReleaseTransaction(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"credit_error_rolls_back", errors.New("wallet write failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			disputes := mockrepo.NewMockDisputeRepository(ctrl)
			escrows := mockrepo.NewMockEscrowAccountRepository(ctrl)
			orders := mockrepo.NewMockOrderRepository(ctrl)
			txm := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)
			ctx := context.Background()
			dispute := &entity.Dispute{ID: uuid.New(), ShopID: uuid.New(), OrderID: uuid.New(), Status: entity.DisputeStatusPending}
			current := *dispute
			orderID := dispute.OrderID.String()
			account := &entity.EscrowAccount{
				ID: uuid.New(), OrderID: &dispute.OrderID, Status: entity.EscrowAccountDisputed, TotalAmountCents: 10000, CommissionCents: 500,
			}
			disputes.EXPECT().FindByID(ctx, dispute.ID).Return(dispute, nil)
			escrows.EXPECT().FindByOrderID(ctx, orderID).Return(account, nil)
			txm.EXPECT().BeginTx(ctx).Return(tx, nil)
			disputes.EXPECT().WithTX(tx).Return(disputes)
			escrows.EXPECT().WithTX(tx).Return(escrows)
			escrows.EXPECT().FindByIDForUpdate(ctx, account.ID.String()).Return(account, nil)
			disputes.EXPECT().FindByID(ctx, dispute.ID).Return(&current, nil)
			orders.EXPECT().WithTX(tx).Return(orders)
			orders.EXPECT().FindByIDAdmin(ctx, orderID).Return(&entity.Order{ID: orderID, ShopID: dispute.ShopID.String()}, nil)
			escrows.EXPECT().ClaimRelease(ctx, account.ID.String(), entity.EscrowAccountDisputed, int64(9500)).Return(true, nil)
			creditCalls := 0
			credit := disputeCreditFunc(func(creditCtx context.Context, creditTx repository.Tx, req *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error) {
				creditCalls++
				shop, err := tenant.FromContext(creditCtx)
				require.NoError(t, err)
				require.Equal(t, dispute.ShopID, shop.ID)
				require.Equal(t, tx, creditTx)
				require.EqualValues(t, 9500, req.AmountCents)
				require.Equal(t, entity.WalletTxSaleCredit, req.TransactionType)
				require.Equal(t, "dispute_resolution", *req.ReferenceType)
				require.Equal(t, dispute.ID.String(), *req.ReferenceID)
				return &walletusecase.CreditWalletResponse{}, tc.err
			})
			if tc.err == nil {
				disputes.EXPECT().Update(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, d *entity.Dispute) error {
					require.Equal(t, entity.DisputeStatusResolvedMerchant, d.Status)
					return nil
				})
				tx.EXPECT().Commit().Return(nil)
			} else {
				tx.EXPECT().Rollback().Return(nil)
			}
			uc := NewResolveDisputeUsecase(disputes, escrows, credit, txm, orders, nil, &disputeAdjudicationReadRepo{})
			result, err := uc.Execute(ctx, &ResolveDisputeRequest{DisputeID: dispute.ID, Resolution: "merchant_wins"})
			require.Equal(t, 1, creditCalls)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Nil(t, result)
				require.Equal(t, entity.DisputeStatusPending, current.Status)
			} else {
				require.NoError(t, err)
				require.Equal(t, entity.DisputeStatusResolvedMerchant, result.Status)
			}
		})
	}
}

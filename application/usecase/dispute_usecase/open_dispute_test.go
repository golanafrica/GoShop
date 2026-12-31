package disputeusecase

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestOpenDisputeReReadsEscrowUnderLock(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"concurrent_release", nil},
		{"lookup_failure", errors.New("dispute database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			disputes := mockrepo.NewMockDisputeRepository(ctrl)
			orders := mockrepo.NewMockOrderRepository(ctrl)
			escrows := mockrepo.NewMockEscrowAccountRepository(ctrl)
			txm := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)
			shopID, orderID := uuid.New(), uuid.New()
			orderIDStr := orderID.String()
			ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
			stale := &entity.EscrowAccount{ID: uuid.New(), OrderID: &orderID, Status: entity.EscrowAccountFundsHeld}
			locked := *stale
			locked.Status = entity.EscrowAccountFullyReleased
			orders.EXPECT().FindByID(ctx, orderIDStr).Return(&entity.Order{ID: orderIDStr, ShopID: shopID.String(), Status: string(entity.OrderStatusConfirmed)}, nil)
			escrows.EXPECT().FindByOrderID(ctx, orderIDStr).Return(stale, nil)
			txm.EXPECT().BeginTx(ctx).Return(tx, nil)
			disputes.EXPECT().WithTX(tx).Return(disputes)
			orders.EXPECT().WithTX(tx).Return(orders).AnyTimes()
			escrows.EXPECT().WithTX(tx).Return(escrows)
			escrows.EXPECT().FindByIDForUpdate(ctx, stale.ID.String()).Return(&locked, nil)
			disputes.EXPECT().ExistsByOrderID(ctx, orderID).Return(false, tc.err)
			if tc.err == nil {
				disputes.EXPECT().Create(ctx, gomock.Any()).Return(nil)
				tx.EXPECT().Commit().Return(nil)
			} else {
				tx.EXPECT().Rollback().Return(nil)
			}

			uc := NewOpenDisputeUsecase(disputes, orders, escrows, txm)
			result, err := uc.Execute(ctx, &OpenDisputeRequest{
				OrderID: orderIDStr, ShopID: shopID, InitiatorID: uuid.New(), InitiatorRole: entity.RoleCustomer, Reason: "Test dispute",
			})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, entity.DisputeStatusPending, result.Status)
			}
			// No escrow Update expectation: a released escrow must not be overwritten.
			require.Equal(t, entity.EscrowAccountFullyReleased, locked.Status)
		})
	}
}

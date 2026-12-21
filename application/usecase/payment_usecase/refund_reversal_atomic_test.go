package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRefundReversal_AtomicStatusAndReservation(t *testing.T) {
	reverseDBErr := errors.New("reverse DB unavailable")
	terminalErr := errors.New("refund already terminal")
	commitErr := errors.New("commit outcome unavailable")
	reconcileErr := errors.New("reconciliation write unavailable")
	tests := []struct {
		name         string
		claimErr     error
		reverseOK    bool
		reverseErr   error
		commitErr    error
		reconcileErr error
		wantError    string
	}{
		{name: "definitive rejection compensated", reverseOK: true},
		{name: "no reservation reversed", wantError: "affected no row"},
		{name: "reversal database failure", reverseErr: reverseDBErr, wantError: reverseDBErr.Error()},
		{name: "terminal refund cannot be reversed", claimErr: terminalErr, wantError: terminalErr.Error()},
		{name: "commit ambiguity cannot trigger another reversal", reverseOK: true, commitErr: commitErr, wantError: commitErr.Error()},
		{name: "reconciliation persistence failure is returned", reconcileErr: reconcileErr, wantError: reconcileErr.Error()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			refund := &entity.PaymentRefund{
				ID: uuid.New(), PaymentID: uuid.New(), ShopID: uuid.New(),
				AmountCents: 50000, Status: entity.PaymentRefundPending,
			}
			rootRepo := mockrepo.NewMockPaymentRepository(ctrl)
			txRepo := mockrepo.NewMockPaymentRepository(ctrl)
			manager := mockrepo.NewMockTxManager(ctrl)
			tx := mockrepo.NewMockTx(ctrl)
			uc := &RefundPaymentUsecase{paymentRepo: rootRepo, txManager: manager}

			// A unique terminal status transition must precede the aggregate
			// reservation mutation. Both use the exact same transaction repo.
			begin := manager.EXPECT().BeginTx(ctx).Return(tx, nil)
			bind := rootRepo.EXPECT().WithTX(tx).Return(txRepo).After(begin)
			last := txRepo.EXPECT().UpdatePaymentRefundStatus(
				ctx, refund.ID, gomock.Any(), gomock.Any(), entity.PaymentRefundFailed, "definitive rejection",
			).Return(tt.claimErr).After(bind)
			if tt.claimErr == nil {
				last = txRepo.EXPECT().ReverseRefundAmountAndRecompute(
					ctx, refund.PaymentID, refund.AmountCents,
				).Return(tt.reverseOK, tt.reverseErr).After(last)
			}
			var rollbackErr error
			if tt.claimErr == nil && tt.reverseErr == nil && tt.reverseOK {
				last = tx.EXPECT().Commit().Return(tt.commitErr).After(last)
				rollbackErr = sql.ErrTxDone
			}
			rollback := tx.EXPECT().Rollback().Return(rollbackErr).After(last)

			if tt.wantError != "" {
				// The failed transaction must be rolled back before marking
				// reconciliation. This guarded write never reverses funds.
				rootRepo.EXPECT().UpdatePaymentRefundStatus(ctx, refund.ID, gomock.Any(), gomock.Any(),
					entity.PaymentRefundReconciliationRequired, gomock.Any(),
				).Return(tt.reconcileErr).After(rollback)
			}
			err := uc.reverseRejectedRefund(ctx, refund, "definitive rejection")
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				require.ErrorContains(t, err, "manual reconciliation required")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

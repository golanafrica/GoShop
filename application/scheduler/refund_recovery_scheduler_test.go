package scheduler

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRefundRecovery_UnknownCashoutOutcomePreservesReservation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		providerRef *string
		repoErr     error
	}{
		{name: "missing reference"},
		{name: "original pay-in reference", providerRef: stringPointerForRefundRecovery("payin-123")},
		{name: "database failure", repoErr: errors.New("database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
			refund := &entity.PaymentRefund{
				ID: uuid.New(), PaymentID: uuid.New(), ShopID: uuid.New(),
				AmountCents: 10000, Status: entity.PaymentRefundPending, ProviderRef: tc.providerRef,
			}

			// Only reconciliation may be written: the original payment must not
			// be read as refund evidence, neither terminal status nor reversal
			// (or a second provider refund) is authorized.
			paymentRepo.EXPECT().UpdatePaymentRefundStatus(
				ctx, refund.ID, entity.PaymentRefundReconciliationRequired, gomock.Any(),
			).DoAndReturn(func(_ context.Context, _ uuid.UUID, _ entity.PaymentRefundStatus, reason string) error {
				require.Contains(t, reason, "refund-specific provider outcome unavailable")
				return tc.repoErr
			})
			s := &RefundRecoveryScheduler{paymentRepo: paymentRepo, logger: zerolog.Nop()}
			err := s.processOne(ctx, refund)
			if tc.repoErr != nil {
				require.ErrorIs(t, err, tc.repoErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRefundRecovery_RejectsNonPendingInput(t *testing.T) {
	ctrl := gomock.NewController(t)
	s := &RefundRecoveryScheduler{paymentRepo: mockrepo.NewMockPaymentRepository(ctrl), logger: zerolog.Nop()}
	for _, status := range []entity.PaymentRefundStatus{
		entity.PaymentRefundCompleted, entity.PaymentRefundFailed, entity.PaymentRefundReconciliationRequired,
	} {
		require.Error(t, s.processOne(context.Background(), &entity.PaymentRefund{Status: status}))
	}
	require.Error(t, s.processOne(context.Background(), nil))
}

func stringPointerForRefundRecovery(s string) *string {
	return &s
}

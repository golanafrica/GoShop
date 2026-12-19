package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type refundRecoveryTestRepo struct {
	repository.PaymentRepository
	mark func(context.Context, *entity.PaymentRefund, int, string) (bool, error)
}

func (r refundRecoveryTestRepo) MarkLegacyPendingRefundForReconciliation(ctx context.Context, candidate *entity.PaymentRefund, minAge int, reason string) (bool, error) {
	return r.mark(ctx, candidate, minAge, reason)
}

func TestRefundRecovery_UnknownCashoutOutcomePreservesReservation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		providerRef *string
		changed     bool
		repoErr     error
	}{
		{name: "missing reference", changed: true},
		{name: "original pay-in reference", providerRef: stringPointerForRefundRecovery("payin-123"), changed: true},
		{name: "stale candidate"},
		{name: "database failure", repoErr: errors.New("database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ctx := context.Background()
			paymentRepo := mockrepo.NewMockPaymentRepository(ctrl)
			refund := &entity.PaymentRefund{
				ID: uuid.New(), PaymentID: uuid.New(), ShopID: uuid.New(),
				AmountCents: 10000, Status: entity.PaymentRefundPending, ProviderRef: tc.providerRef,
				UpdatedAt: time.Now().Add(-time.Hour),
			}
			calls := 0
			// No generic status update, provider lookup, reversal or money
			// mutation may be invoked. The exact aged snapshot is required.
			repo := refundRecoveryTestRepo{PaymentRepository: paymentRepo, mark: func(gotCtx context.Context, got *entity.PaymentRefund, minAge int, reason string) (bool, error) {
				calls++
				require.Equal(t, ctx, gotCtx)
				require.Equal(t, refund, got)
				require.Equal(t, 30, minAge)
				require.Contains(t, reason, "refund-specific provider outcome unavailable")
				return tc.changed, tc.repoErr
			}}
			s := &RefundRecoveryScheduler{paymentRepo: repo, logger: zerolog.Nop(), minAgeMinutes: 30}
			changed, err := s.processOne(ctx, refund)
			require.Equal(t, 1, calls)
			require.Equal(t, tc.changed, changed)
			if tc.repoErr != nil {
				require.ErrorIs(t, err, tc.repoErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRefundRecovery_RejectsNonPendingInputAndMissingCapability(t *testing.T) {
	ctrl := gomock.NewController(t)
	s := &RefundRecoveryScheduler{paymentRepo: mockrepo.NewMockPaymentRepository(ctrl), logger: zerolog.Nop()}
	for _, status := range []entity.PaymentRefundStatus{
		entity.PaymentRefundCompleted, entity.PaymentRefundFailed, entity.PaymentRefundReconciliationRequired,
		entity.PaymentRefundRequested, entity.PaymentRefundCancelled, entity.PaymentRefundPending,
	} {
		changed, err := s.processOne(context.Background(), &entity.PaymentRefund{Status: status})
		require.Error(t, err)
		require.False(t, changed)
	}
	changed, err := s.processOne(context.Background(), nil)
	require.Error(t, err)
	require.False(t, changed)
	// No database/lock required when the capability is absent.
	require.ErrorContains(t, s.Run(context.Background()), "legacy refund recovery repository unavailable")
}

func stringPointerForRefundRecovery(s string) *string {
	return &s
}

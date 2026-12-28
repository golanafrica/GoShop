package payment

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type stubResult struct {
	rowsAffected int64
	err          error
}

func (r stubResult) LastInsertId() (int64, error) {
	return 0, nil
}

func (r stubResult) RowsAffected() (int64, error) {
	return r.rowsAffected, r.err
}

type stubTx struct {
	repository.Tx
	lastQuery string
	lastArgs  []interface{}
	queries   []string
	result    sql.Result
	err       error
}

func (s *stubTx) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	s.lastQuery = query
	s.lastArgs = args
	s.queries = append(s.queries, query)
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return stubResult{rowsAffected: 1}, nil
}

func newH02TestContext(shopID uuid.UUID) context.Context {
	return tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
}

func TestPaymentRepository_Update_Success_OCCAndGuards(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	providerRef := "prov-ref-123"
	tx := &stubTx{result: stubResult{rowsAffected: 1}}
	repo := NewPaymentRepositoryPostgres(nil).WithTX(tx)

	p := &entity.Payment{
		ID:          paymentID,
		ShopID:      shopID,
		ProviderRef: &providerRef,
		Status:      entity.PaymentStatusSuccess,
		Metadata:    map[string]interface{}{"k": "v"},
		Version:     2,
	}

	err := repo.Update(newH02TestContext(shopID), p)
	require.NoError(t, err)
	require.Equal(t, int64(3), p.Version)

	require.Len(t, tx.lastArgs, 15)
	require.Equal(t, int64(2), tx.lastArgs[14])

	require.NotContains(t, tx.lastQuery, "refunded_amount_cents")
	require.Contains(t, tx.lastQuery, "CASE WHEN commission_status = 'collected'")
	require.Contains(t, tx.lastQuery, "status NOT IN ('refunded', 'partially_refunded')")
	require.Contains(t, tx.lastQuery, "version = version + 1")
}

func TestPaymentRepository_Update_VersionConflict(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	tx := &stubTx{result: stubResult{rowsAffected: 0}}
	repo := NewPaymentRepositoryPostgres(nil).WithTX(tx)

	p := &entity.Payment{
		ID:       paymentID,
		ShopID:   shopID,
		Status:   entity.PaymentStatusPending,
		Metadata: map[string]interface{}{},
		Version:  2,
	}

	err := repo.Update(newH02TestContext(shopID), p)
	require.Error(t, err)
	require.ErrorIs(t, err, repository.ErrPaymentConcurrentModification)
	require.Equal(t, int64(2), p.Version)
}

func TestPaymentRepository_Update_RowsAffectedError(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	rowsErr := errors.New("rows affected failure")
	tx := &stubTx{result: stubResult{rowsAffected: 0, err: rowsErr}}
	repo := NewPaymentRepositoryPostgres(nil).WithTX(tx)

	p := &entity.Payment{
		ID:       paymentID,
		ShopID:   shopID,
		Status:   entity.PaymentStatusPending,
		Metadata: map[string]interface{}{},
		Version:  2,
	}

	err := repo.Update(newH02TestContext(shopID), p)
	require.Error(t, err)
	require.ErrorIs(t, err, rowsErr)
	require.Equal(t, int64(2), p.Version)
}

func TestPaymentRepository_AllMutationsIncrementVersion(t *testing.T) {
	shopID := uuid.New()
	paymentID := uuid.New()
	ctx := newH02TestContext(shopID)

	tests := []struct {
		name string
		run  func(repo repository.PaymentRepository) error
	}{
		{
			name: "UpdatePaymentMetadata",
			run: func(repo repository.PaymentRepository) error {
				return repo.UpdatePaymentMetadata(ctx, paymentID, map[string]interface{}{"foo": "bar"})
			},
		},
		{
			name: "UpdateCommissionStatus",
			run: func(repo repository.PaymentRepository) error {
				return repo.UpdateCommissionStatus(ctx, paymentID.String(), "collected", 150)
			},
		},
		{
			name: "AddRefundAmount",
			run: func(repo repository.PaymentRepository) error {
				ok, err := repo.AddRefundAmount(ctx, paymentID, 500, entity.PaymentStatusPartiallyRefunded)
				require.True(t, ok)
				return err
			},
		},
		{
			name: "ReverseRefundAmount",
			run: func(repo repository.PaymentRepository) error {
				ok, err := repo.ReverseRefundAmount(ctx, paymentID, 500, entity.PaymentStatusSuccess)
				require.True(t, ok)
				return err
			},
		},
		{
			name: "ReverseRefundAmountAndRecompute",
			run: func(repo repository.PaymentRepository) error {
				ok, err := repo.ReverseRefundAmountAndRecompute(ctx, paymentID, 500)
				require.True(t, ok)
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tx := &stubTx{result: stubResult{rowsAffected: 1}}
			repo := NewPaymentRepositoryPostgres(nil).WithTX(tx)

			err := tc.run(repo)
			require.NoError(t, err)
			require.Len(t, tx.queries, 1)
			require.Contains(t, tx.queries[0], "version = version + 1")
		})
	}
}

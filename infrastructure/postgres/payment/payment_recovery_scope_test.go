package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestUpdatePaymentMetadata_TenantScope(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	repo := NewPaymentRepositoryPostgres(db)
	shopID, paymentID := uuid.New(), uuid.New()
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	metadata := map[string]interface{}{"last_refund_amount": 100}

	// No database call is allowed without a tenant.
	require.Error(t, repo.UpdatePaymentMetadata(context.Background(), paymentID, metadata))

	const query = `
		UPDATE payments SET metadata = $1, version = version + 1, updated_at = NOW()
		WHERE id = $2 AND shop_id = $3
	`
	mock.ExpectExec(query).WithArgs([]byte(`{"last_refund_amount":100}`), paymentID.String(), shopID.String()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.UpdatePaymentMetadata(ctx, paymentID, metadata))

	mock.ExpectExec(query).WithArgs([]byte(`{"last_refund_amount":100}`), paymentID.String(), shopID.String()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	// An ID in another shop is indistinguishable from a missing ID.
	require.ErrorIs(t, repo.UpdatePaymentMetadata(ctx, paymentID, metadata), repository.ErrPaymentNotFound)

	mock.ExpectExec(query).WithArgs([]byte(`{"last_refund_amount":100}`), paymentID.String(), shopID.String()).
		WillReturnResult(sqlmock.NewErrorResult(errors.New("rows affected unavailable")))
	require.ErrorContains(t, repo.UpdatePaymentMetadata(ctx, paymentID, metadata), "rows affected")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFindStuckPayments_ScanCompleteProjection(t *testing.T) {
	const projection = `
		SELECT id, shop_id, order_id, provider, provider_ref, amount_cents, currency,
		       customer_phone, customer_email, description, status, metadata,
		       initiated_at, completed_at, expires_at,
		       reference_type, reference_id, webhook_external_id,
		       COALESCE(provider_fees_cents, 0),
		       COALESCE(refunded_amount_cents, 0),
		       COALESCE(commission_cents, 0),
		       COALESCE(commission_rate_bps, 0),
		       COALESCE(commission_status, 'pending'),
		       commission_collected_at, created_at, updated_at, version
		FROM payments
		WHERE status IN ('pending', 'processing')
	`
	const suffix = `
		AND updated_at < NOW() - ($1 || ' minutes')::interval
		ORDER BY updated_at ASC
		LIMIT $2
	`

	for _, tc := range []struct {
		name       string
		predicate  string
		minutes    int
		missingRef bool
	}{
		{name: "with provider ref", predicate: "AND provider_ref IS NOT NULL AND provider_ref <> ''", minutes: 5},
		{name: "missing provider ref", predicate: "AND (provider_ref IS NULL OR provider_ref = '')", minutes: 15, missingRef: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			repo := NewPaymentRepositoryPostgres(db)

			id, shopID, orderID := uuid.New(), uuid.New(), uuid.New()
			now := time.Now().UTC()
			var providerRef interface{} = "provider-42"
			if tc.missingRef {
				providerRef = nil
			}
			rows := sqlmock.NewRows([]string{
				"id", "shop_id", "order_id", "provider", "provider_ref", "amount_cents", "currency",
				"customer_phone", "customer_email", "description", "status", "metadata",
				"initiated_at", "completed_at", "expires_at", "reference_type", "reference_id", "webhook_external_id",
				"provider_fees_cents", "refunded_amount_cents", "commission_cents", "commission_rate_bps",
				"commission_status", "commission_collected_at", "created_at", "updated_at", "version",
			}).AddRow(id.String(), shopID.String(), orderID.String(), "yenga_pay", providerRef, int64(10000), "XOF",
				nil, nil, nil, "pending", []byte("{}"), now, nil, nil, "order", orderID.String(), "event-42",
				int64(111), int64(222), int64(333), int64(444), "pending", nil, now, now, int64(1))
			mock.ExpectQuery(projection + tc.predicate + suffix).WithArgs(tc.minutes, 50).WillReturnRows(rows)

			var payments []*entity.Payment
			if tc.missingRef {
				payments, err = repo.FindStuckPaymentsMissingProviderRef(context.Background(), 0, 0)
			} else {
				payments, err = repo.FindStuckNonTerminalPayments(context.Background(), 0, 0)
			}
			require.NoError(t, err)
			require.Len(t, payments, 1)
			p := payments[0]
			require.Equal(t, id, p.ID)
			require.Equal(t, shopID, p.ShopID)
			require.Equal(t, orderID, p.OrderID)
			require.Equal(t, int64(111), p.ProviderFeesCents)
			require.Equal(t, int64(222), p.RefundedAmountCents)
			require.Equal(t, int64(333), p.CommissionCents)
			require.Equal(t, 444, p.CommissionRateBps)
			require.NotNil(t, p.ReferenceType)
			require.Equal(t, "order", *p.ReferenceType)
			require.NotNil(t, p.ReferenceID)
			require.Equal(t, orderID.String(), *p.ReferenceID)
			require.NotNil(t, p.WebhookExternalID)
			require.Equal(t, "event-42", *p.WebhookExternalID)
			if tc.missingRef {
				require.Nil(t, p.ProviderRef)
			} else {
				require.NotNil(t, p.ProviderRef)
				require.Equal(t, "provider-42", *p.ProviderRef)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

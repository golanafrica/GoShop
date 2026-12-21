package integration

import (
	"context"
	"errors"
	"sync"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	paymentpostgres "Goshop/infrastructure/postgres/payment"
	txmanager "Goshop/infrastructure/postgres/tx_manager"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundRequest_ConcurrentDistinctKeysAndSameKeyReplay(t *testing.T) {
	shopID := uuid.MustParse(createTestShop(t))
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	paymentID := uuid.New()
	_, err := sharedDB.Exec(`
		INSERT INTO payments (id, shop_id, order_id, provider, provider_ref, amount_cents, status, refunded_amount_cents)
		VALUES ($1, $2, $3, 'yenga_pay', 'test-ref-' || $1:::uuid::text, 50000, 'success', 0)
	`, paymentID, shopID, uuid.New())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sharedDB.Exec("DELETE FROM payment_refunds WHERE payment_id = $1", paymentID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM payments WHERE id = $1", paymentID)
		require.NoError(t, err)
	})

	repo := paymentpostgres.NewPaymentRepositoryPostgres(sharedDB)
	// Nil registry proves the request path does not call a provider.
	uc := paymentusecase.NewRefundPaymentUsecase(repo, nil, txmanager.NewTxManagerPostgresInfra(sharedDB))
	type result struct {
		key string
		resp *paymentdto.PaymentResponse
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		key := uuid.NewString()
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, err := uc.Execute(ctx, &paymentdto.RefundPaymentRequest{
				PaymentID: paymentID.String(), IdempotencyKey: key,
			})
			results <- result{key: key, resp: resp, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var winner result
	var successes, conflicts int
	for r := range results {
		if r.err == nil {
			successes++
			winner = r
		} else {
			require.True(t, errors.Is(r.err, repository.ErrRefundRequestConflict), "%v", r.err)
			conflicts++
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, conflicts)
	require.Equal(t, entity.PaymentRefundRequested, winner.resp.RefundRequestStatus)
	replay, err := uc.Execute(ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: paymentID.String(), IdempotencyKey: winner.key,
	})
	require.NoError(t, err)
	require.Equal(t, winner.resp.RefundRequestID, replay.RefundRequestID)

	var count int
	require.NoError(t, sharedDB.QueryRow("SELECT COUNT(*) FROM payment_refunds WHERE payment_id = $1 AND status = 'requested'", paymentID).Scan(&count))
	require.Equal(t, 1, count)
	p, err := repo.FindByID(ctx, paymentID)
	require.NoError(t, err)
	require.Equal(t, int64(0), p.RefundedAmountCents)
	require.Equal(t, entity.PaymentStatusSuccess, p.Status)
}

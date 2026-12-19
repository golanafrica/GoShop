package integration

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"Goshop/application/scheduler"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	paymentpostgres "Goshop/infrastructure/postgres/payment"
	"Goshop/tests/testutils"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// Independent scheduler instances must never steal an active lock and must
// be able to resume after the first process's context is cancelled. Keep the
// first pool open: closing it would hide a leaked session advisory lock.
type refundRecoveryLockProbeRepo struct {
	repository.PaymentRepository
	repository.LegacyRefundRecoveryRepository
	find func(context.Context, int, int) ([]*entity.PaymentRefund, error)
}

func (r refundRecoveryLockProbeRepo) FindStuckPendingRefunds(ctx context.Context, age, limit int) ([]*entity.PaymentRefund, error) {
	return r.find(ctx, age, limit)
}

func TestRefundRecoveryScheduler_CancelledLockAllowsRestart(t *testing.T) {
	db, err := sql.Open("postgres", testutils.GetTestDBConnString())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	base := paymentpostgres.NewPaymentRepositoryPostgres(sharedDB)
	recovery, ok := base.(repository.LegacyRefundRecoveryRepository)
	require.True(t, ok)
	entered := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	firstRepo := refundRecoveryLockProbeRepo{PaymentRepository: base, LegacyRefundRecoveryRepository: recovery,
		find: func(ctx context.Context, _, _ int) ([]*entity.PaymentRefund, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
	first := scheduler.NewRefundRecoveryScheduler(db, firstRepo, nil, zerolog.Nop())
	done := make(chan error, 1)
	go func() { done <- first.Run(ctx) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("scheduler did not hold the lock: %v", err)
	case <-ctx.Done():
		t.Fatal("scheduler did not start")
	}
	calls := 0
	secondRepo := refundRecoveryLockProbeRepo{PaymentRepository: base, LegacyRefundRecoveryRepository: recovery,
		find: func(context.Context, int, int) ([]*entity.PaymentRefund, error) {
			calls++
			return nil, nil
		}}
	second := scheduler.NewRefundRecoveryScheduler(sharedDB, secondRepo, nil, zerolog.Nop())
	require.NoError(t, second.Run(ctx))
	require.Zero(t, calls, "another instance must skip while the lock is held")
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled scheduler did not return")
	}
	// database/sql may finish the automatic rollback asynchronously.
	restartCtx, restartCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer restartCancel()
	deadline := time.Now().Add(4*time.Second)
	for calls == 0 && time.Now().Before(deadline) {
		require.NoError(t, second.Run(restartCtx))
		if calls == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	require.Equal(t, 1, calls, "restart must obtain the lock without closing the first pool")
}

func TestRefundRecoveryScheduler_StaleSnapshotAndConcurrentRecovery(t *testing.T) {
	f := setupProtectedRefund(t)
	// A legacy pending refund already reserved principal on its payment.
	_, err := sharedDB.Exec("UPDATE payments SET refunded_amount_cents=5000,status='partially_refunded' WHERE id=$1", f.paymentID)
	require.NoError(t, err)
	id := uuid.New()
	_, err = sharedDB.Exec(`
		INSERT INTO payment_refunds (id,payment_id,shop_id,amount_cents,status,idempotency_key,
			provider_ref,provider_error,created_at,updated_at)
		VALUES ($1,$2,$3,5000,'pending',$4,'original-pay-in','earlier timeout',
			NOW()-INTERVAL '2 days',NOW()-INTERVAL '2 days')
	`, id, f.paymentID, f.shopID, uuid.NewString())
	require.NoError(t, err)
	repo := paymentpostgres.NewPaymentRepositoryPostgres(sharedDB)
	recovery, ok := repo.(repository.LegacyRefundRecoveryRepository)
	require.True(t, ok)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	load := func() *entity.PaymentRefund {
		rows, err := repo.FindStuckPendingRefunds(ctx, 30, 1000)
		require.NoError(t, err)
		for _, row := range rows {
			if row.ID == id {
				return row
			}
		}
		t.Fatal("aged legacy refund missing")
		return nil
	}
	mark := func(p *entity.PaymentRefund) (bool,error) {
		return recovery.MarkLegacyPendingRefundForReconciliation(ctx,p,30,"manual reconciliation required")
	}
	old := load()
	// A concurrent process refreshed the evidence, even without changing
	// the pending status. Do not overwrite a newly updated refund.
	_, err = sharedDB.Exec("UPDATE payment_refunds SET updated_at=NOW(),provider_error='new evidence' WHERE id=$1",id)
	require.NoError(t,err)
	changed, err := mark(old)
	require.NoError(t,err)
	require.False(t,changed)
	var status, providerError string
	require.NoError(t,sharedDB.QueryRow("SELECT status,provider_error FROM payment_refunds WHERE id=$1",id).Scan(&status,&providerError))
	require.Equal(t,"pending",status)
	require.Equal(t,"new evidence",providerError)

	// Aged again: a foreign identity and an outdated snapshot fail closed.
	_, err = sharedDB.Exec("UPDATE payment_refunds SET updated_at=NOW()-INTERVAL '1 day' WHERE id=$1",id)
	require.NoError(t,err)
	current := load()
	foreign := *current
	foreign.ShopID=uuid.New()
	changed, err=mark(&foreign)
	require.NoError(t,err)
	require.False(t,changed)
	changed, err=mark(old)
	require.NoError(t,err)
	require.False(t,changed)

	// A terminal state winning the race must not be overwritten.
	_, err = sharedDB.Exec("UPDATE payment_refunds SET status='completed' WHERE id=$1",id)
	require.NoError(t,err)
	changed, err=mark(current)
	require.NoError(t,err)
	require.False(t,changed)
	require.NoError(t,sharedDB.QueryRow("SELECT status FROM payment_refunds WHERE id=$1",id).Scan(&status))
	require.Equal(t,"completed",status)
	// Restore only this synthetic fixture to simulate the pending race.
	_, err = sharedDB.Exec("UPDATE payment_refunds SET status='pending',updated_at=NOW()-INTERVAL '1 day' WHERE id=$1",id)
	require.NoError(t,err)
	current=load()
	type result struct { changed bool; err error }
	results:=make(chan result,2)
	start:=make(chan struct{})
	for i:=0;i<2;i++ {
		go func(){ <-start; changed,err:=mark(current); results<-result{changed,err} }()
	}
	close(start)
	a,b:=<-results,<-results
	require.NoError(t,a.err)
	require.NoError(t,b.err)
	require.NotEqual(t,a.changed,b.changed,"one compare-and-set winner")
	require.NoError(t,sharedDB.QueryRow("SELECT status,provider_error FROM payment_refunds WHERE id=$1",id).Scan(&status,&providerError))
	require.Equal(t,"reconciliation_required",status)
	require.Equal(t,"new evidence",providerError,"keep previous provider diagnostic")
	// A replay leaves even the review timestamp unchanged.
	var before,after time.Time
	require.NoError(t,sharedDB.QueryRow("SELECT updated_at FROM payment_refunds WHERE id=$1",id).Scan(&before))
	changed,err=mark(current)
	require.NoError(t,err)
	require.False(t,changed)
	require.NoError(t,sharedDB.QueryRow("SELECT updated_at FROM payment_refunds WHERE id=$1",id).Scan(&after))
	require.Equal(t,before,after)
	var refunded int64
	require.NoError(t,sharedDB.QueryRow("SELECT refunded_amount_cents,status FROM payments WHERE id=$1",f.paymentID).Scan(&refunded,&status))
	require.Equal(t,int64(5000),refunded)
	require.Equal(t,"partially_refunded",status)
}

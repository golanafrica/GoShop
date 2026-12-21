package integration

import (
	"context"
	"database/sql"
	"testing"
	"time"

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

type protectedRefundFixture struct {
	ctx context.Context
	shopID, orderID, paymentID, escrowID uuid.UUID
	repo repository.PaymentRepository
	manager repository.TxManager
	uc *paymentusecase.RefundPaymentUsecase
}

func setupProtectedRefund(t *testing.T, retainUncertain ...bool) protectedRefundFixture {
	t.Helper()
	f := protectedRefundFixture{
		shopID: uuid.MustParse(createTestShop(t)),
		orderID: uuid.New(), paymentID: uuid.New(), escrowID: uuid.New(),
	}
	customerID := createTestCustomer(t, f.shopID.String())
	f.ctx = tenant.WithTenant(context.Background(), &entity.Shop{ID: f.shopID})
	f.repo = paymentpostgres.NewPaymentRepositoryPostgres(sharedDB)
	f.manager = txmanager.NewTxManagerPostgresInfra(sharedDB)
	f.uc = paymentusecase.NewRefundPaymentUsecase(f.repo, nil, f.manager)
	_, err := sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, 50000, 'pending_confirmation', 'cash_on_delivery', NOW(), NOW())
	`, f.orderID, customerID, f.shopID)
	require.NoError(t, err)
	_, err = sharedDB.Exec(`
		INSERT INTO payments (id, shop_id, order_id, provider, provider_ref, amount_cents, status, refunded_amount_cents,
		                      reference_type, reference_id, provider_fees_cents)
		VALUES ($1, $2, $3, 'yenga_pay', 'test-ref-' || $1::uuid::text, 50000, 'success', 0, 'order', $3, 1000)
	`, f.paymentID, f.shopID, f.orderID)
	require.NoError(t, err)
	_, err = sharedDB.Exec(`
		INSERT INTO escrow_accounts (id, order_id, source_type, total_amount_cents, commission_cents, status)
		VALUES ($1, $2, 'order', 49000, 1000, 'funds_held')
	`, f.escrowID, f.orderID)
	require.NoError(t, err)
	t.Cleanup(func() {
		// Explicit opt-in for a committed, deliberately irreversible sandbox
		// claim. Never disable production SQL guards for test cleanup.
		if len(retainUncertain) > 0 && retainUncertain[0] && hasUncertainRefundFixture(t, f.paymentID) {
			t.Logf("retaining isolated sandbox uncertainty fixture %s", f.paymentID)
			return
		}
		// Each test owns this fixture. Remove its test-only unsent intent
		// through the production cancellation capability before deletion.
		var refundID uuid.UUID
		err := sharedDB.QueryRow("SELECT id FROM payment_refunds WHERE payment_id = $1 AND status = 'requested'", f.paymentID).Scan(&refundID)
		if err == nil {
			require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, refundID))
		} else {
			require.ErrorIs(t, err, sql.ErrNoRows)
		}
		_, err = sharedDB.Exec("DELETE FROM payment_refunds WHERE payment_id = $1", f.paymentID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM escrow_accounts WHERE id = $1", f.escrowID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM payments WHERE id = $1", f.paymentID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM orders WHERE id = $1", f.orderID)
		require.NoError(t, err)
	})
	return f
}

func TestRefundEscrowProtection_BlocksReleaseAndSupportsUnsubmittedCancellation(t *testing.T) {
	f := setupProtectedRefund(t)
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	})
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundRequested, resp.RefundRequestStatus)
	require.Equal(t, entity.RefundFundingEscrowProtected, resp.RefundFundingStatus)
	require.Equal(t, int64(49000), resp.RefundProtectedEscrowCents)
	require.Equal(t, int64(50000), resp.RefundRequestAmountCents)

	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.ErrorContains(t, err, "protected by an unresolved refund")
	_, err = sharedDB.Exec("UPDATE orders SET refund_hold_id = NULL WHERE id = $1", f.orderID)
	require.ErrorContains(t, err, "active refund hold")

	refundID := uuid.MustParse(resp.RefundRequestID)
	// A different tenant cannot cancel a protected request.
	foreign := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	require.ErrorIs(t, f.uc.CancelRefundRequest(foreign, f.paymentID, refundID), repository.ErrPaymentNotFound)

	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, refundID))
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, refundID))
	var status string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM payment_refunds WHERE id = $1", refundID).Scan(&status))
	require.Equal(t, "cancelled", status)
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.NoError(t, err)
	p, err := f.repo.FindByID(f.ctx, f.paymentID)
	require.NoError(t, err)
	require.Equal(t, int64(0), p.RefundedAmountCents)
	require.Equal(t, entity.PaymentStatusSuccess, p.Status)
}

func TestRefundEscrowProtection_ConcurrentReleaseWaitsForIntent(t *testing.T) {
	f := setupProtectedRefund(t)
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	row := &entity.PaymentRefund{
		ID: uuid.New(), PaymentID: f.paymentID, ShopID: f.shopID,
		AmountCents: 50000, Status: entity.PaymentRefundRequested,
		RequestedFull: true, IdempotencyKey: uuid.NewString(),
	}
	require.NoError(t, f.repo.WithTX(tx).CreatePaymentRefund(f.ctx, row))
	require.Equal(t, entity.RefundFundingEscrowProtected, row.FundingStatus)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := sharedDB.ExecContext(ctx, "UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
		done <- err
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("release did not wait for uncommitted refund: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	require.ErrorContains(t, <-done, "protected by an unresolved refund")
	var status string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM escrow_accounts WHERE id = $1", f.escrowID).Scan(&status))
	require.Equal(t, "funds_held", status)
}

func TestRefundEscrowProtection_ReleasedEscrowRequiresReview(t *testing.T) {
	f := setupProtectedRefund(t)
	_, err := sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.NoError(t, err)
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	})
	require.NoError(t, err)
	require.Equal(t, entity.RefundFundingReviewRequired, resp.RefundFundingStatus)
	require.Zero(t, resp.RefundProtectedEscrowCents)
	require.Equal(t, entity.PaymentRefundRequested, resp.RefundRequestStatus)
}

func TestRefundEscrowProtection_LegacyAmbiguousRefundBlocksRelease(t *testing.T) {
	f := setupProtectedRefund(t)
	refundID := uuid.New()
	_, err := sharedDB.Exec(`
		INSERT INTO payment_refunds (id, payment_id, shop_id, amount_cents, status, idempotency_key)
		VALUES ($1, $2, $3, 50000, 'reconciliation_required', $4)
	`, refundID, f.paymentID, f.shopID, uuid.NewString())
	require.NoError(t, err)
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.ErrorContains(t, err, "protected by an unresolved refund")
	require.ErrorIs(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, refundID), repository.ErrRefundRequestConflict)
}

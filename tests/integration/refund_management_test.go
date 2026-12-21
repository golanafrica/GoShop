package integration

import (
	"context"
	"testing"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundManagement_OwnerQuoteAndCancellationAudit(t *testing.T) {
	f := setupProtectedRefund(t)
	// Use the same recorded commission as the verified escrow fixture.
	_, err := sharedDB.Exec("UPDATE payments SET commission_cents = 1000 WHERE id = $1", f.paymentID)
	require.NoError(t, err)
	var ownerID uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&ownerID))
	_, err = sharedDB.Exec(`
		INSERT INTO merchant_wallets (shop_id, balance_cents, held_cents, debt_cents)
		VALUES ($1, 10000, 9000, 500)
	`, f.shopID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sharedDB.Exec("DELETE FROM merchant_wallets WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
	})
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	})
	require.NoError(t, err)
	refundID := uuid.MustParse(resp.RefundRequestID)
	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, refundID, ownerID)
	require.NoError(t, err)
	require.Nil(t, view.FundingQuote)
	require.Equal(t, "responsibility_review_required", view.FundingBlocker)

	_, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, refundID, uuid.New())
	require.ErrorIs(t, err, repository.ErrRefundRequestNotFound)
	require.ErrorIs(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, refundID, uuid.New()), repository.ErrRefundOwnerRequired)
	require.NoError(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, refundID, ownerID))
	require.NoError(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, refundID, ownerID))
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, refundID, ownerID)
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundCancelled, view.Status)
	require.NotNil(t, view.CancelledAt)
	require.NotNil(t, view.CancelledBy)
	require.Equal(t, ownerID, *view.CancelledBy)
	require.Nil(t, view.FundingQuote)
	// Neither funding quote nor cancellation writes a wallet transaction.
	var balance, held, debt int64
	require.NoError(t, sharedDB.QueryRow("SELECT balance_cents, held_cents, debt_cents FROM merchant_wallets WHERE shop_id = $1", f.shopID).Scan(&balance, &held, &debt))
	require.Equal(t, int64(10000), balance)
	require.Equal(t, int64(9000), held)
	require.Equal(t, int64(500), debt)
}

func TestRefundManagement_PostReleaseRequiresMerchantFunds(t *testing.T) {
	f := setupProtectedRefund(t)
	_, err := sharedDB.Exec("UPDATE payments SET commission_cents = 1000 WHERE id = $1", f.paymentID)
	require.NoError(t, err)
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.NoError(t, err)
	var ownerID uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&ownerID))
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	})
	require.NoError(t, err)
	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, uuid.MustParse(resp.RefundRequestID), ownerID)
	require.NoError(t, err)
	require.Nil(t, view.FundingQuote)
	require.Equal(t, "responsibility_review_required", view.FundingBlocker)
}

func TestRefundManagement_OwnerCreationAndReplayRequireCurrentActiveOwner(t *testing.T) {
	f := setupProtectedRefund(t)
	var ownerID uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&ownerID))
	req := &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	}

	for _, unauthorized := range []uuid.UUID{uuid.Nil, uuid.New()} {
		resp, err := f.uc.ExecuteByOwner(f.ctx, req, unauthorized)
		require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
		require.Nil(t, resp)
	}
	var count int
	require.NoError(t, sharedDB.QueryRow("SELECT COUNT(*) FROM payment_refunds WHERE payment_id = $1", f.paymentID).Scan(&count))
	require.Zero(t, count)
	var hasHold bool
	require.NoError(t, sharedDB.QueryRow("SELECT refund_hold_id IS NOT NULL FROM orders WHERE id = $1", f.orderID).Scan(&hasHold))
	require.False(t, hasHold)

	resp, err := f.uc.ExecuteByOwner(f.ctx, req, ownerID)
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundRequested, resp.RefundRequestStatus)
	replay, err := f.uc.ExecuteByOwner(f.ctx, req, ownerID)
	require.NoError(t, err)
	require.Equal(t, resp.RefundRequestID, replay.RefundRequestID)
	denied, err := f.uc.ExecuteByOwner(f.ctx, req, uuid.New())
	require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
	require.Nil(t, denied)

	_, err = sharedDB.Exec("UPDATE shops SET is_active = FALSE WHERE id = $1", f.shopID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sharedDB.Exec("UPDATE shops SET is_active = TRUE WHERE id = $1", f.shopID)
		require.NoError(t, err)
	})
	denied, err = f.uc.ExecuteByOwner(f.ctx, req, ownerID)
	require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
	require.Nil(t, denied)
	require.NoError(t, sharedDB.QueryRow("SELECT COUNT(*) FROM payment_refunds WHERE payment_id = $1", f.paymentID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, sharedDB.QueryRow("SELECT refund_hold_id IS NOT NULL FROM orders WHERE id = $1", f.orderID).Scan(&hasHold))
	require.True(t, hasHold)
}

func TestRefundManagement_OwnerAuthorizationLocksShopUntilTransactionEnds(t *testing.T) {
	f := setupProtectedRefund(t)
	var ownerID uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&ownerID))

	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	authorizer, ok := f.repo.WithTX(tx).(repository.RefundRequestOwnerAuthorizer)
	require.True(t, ok)
	require.NoError(t, authorizer.LockRefundRequestOwner(f.ctx, ownerID))

	// An update on the shop must wait for the same transaction that
	// authorized the refund. Assert PostgreSQL's lock timeout, not a sleep
	// or a possibly exhausted connection pool.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	other, err := sharedDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = other.Rollback() }()
	_, err = other.ExecContext(ctx, "SET LOCAL lock_timeout = '200ms'")
	require.NoError(t, err)
	_, err = other.ExecContext(ctx, "UPDATE shops SET is_active = FALSE WHERE id = $1", f.shopID)
	require.ErrorContains(t, err, "lock timeout")
	require.NoError(t, other.Rollback())
	require.NoError(t, tx.Rollback())

	_, err = sharedDB.Exec("UPDATE shops SET is_active = FALSE WHERE id = $1", f.shopID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sharedDB.Exec("UPDATE shops SET is_active = TRUE WHERE id = $1", f.shopID)
		require.NoError(t, err)
	})
}

package integration

import (
	"testing"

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
	require.NotNil(t, view.FundingQuote)
	require.Equal(t, int64(49000), view.FundingQuote.EscrowContributionCents)
	require.Equal(t, int64(1000), view.FundingQuote.MerchantWalletContributionCents)
	require.Equal(t, int64(500), view.FundingQuote.MerchantShortfallCents)
	require.Equal(t, "merchant_funds_required", view.FundingBlocker)
	require.False(t, view.FundingQuote.DispatchAllowed)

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
	require.NotNil(t, view.FundingQuote)
	require.Equal(t, int64(49000), view.FundingQuote.MerchantWalletContributionCents)
	require.Equal(t, int64(1000), view.FundingQuote.PlatformContributionCents)
	require.Equal(t, int64(49000), view.FundingQuote.MerchantShortfallCents)
	require.False(t, view.FundingQuote.DispatchAllowed)
}

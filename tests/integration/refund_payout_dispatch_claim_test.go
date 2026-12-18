package integration

import (
	"context"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundPayoutDispatchClaim_OneShotAndNoUnsafeRelease(t *testing.T) {
	f := setupProtectedRefund(t)
	payinRef := "intent-" + uuid.NewString()
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2,
		  customer_phone = '+22671234567',
		  metadata = '{"customer_number":"71234567","payment_source":"OrangeMoneyAPI"}'::jsonb
		WHERE id = $1
	`, f.paymentID, payinRef)
	require.NoError(t, err)
	id, owner := requestPrincipalFixture(t, f, 0)
	t.Cleanup(func() {
		require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
		for _, query := range []string{
			"DELETE FROM refund_payout_dispatch_claims WHERE refund_id = $1",
			"DELETE FROM refund_payin_observations WHERE refund_id = $1",
			"DELETE FROM refund_payin_evidence WHERE refund_id = $1",
			"DELETE FROM refund_payout_identities WHERE refund_id = $1",
		} {
			_, err := sharedDB.Exec(query, id)
			require.NoError(t, err)
		}
	})
	_, err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents) VALUES ($1,2200)", f.shopID)
	require.NoError(t, err)
	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	scope := entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "test-org", ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY"}
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.NoError(t, err)
	makeGuarantee := func(x entity.RefundPayoutPreflightSnapshot) *entity.RefundPayoutProviderGuarantee {
		fee, reserved := int64(200), int64(50200)
		now := time.Now().UTC()
		return &entity.RefundPayoutProviderGuarantee{
			Scope: x.Identity.Scope, LocalReference: x.Identity.LocalReference,
			Destination: x.Identity.DestNumber, Currency: entity.CurrencyXOF,
			PrincipalCents: x.Identity.AmountCents, GuaranteedFeeCeilingCents: &fee,
			ExclusivelyReservedDebitCents: &reserved,
			FeeGuaranteeID: "fee-" + id.String(), LiquidityGuaranteeID: "liquidity-" + id.String(),
			ObservedAt: now, ValidUntil: now.Add(time.Minute),
		}
	}
	noRead := refundGuaranteeReaderFunc(func(context.Context, entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		t.Error("provider read must not be reached")
		return nil, repository.ErrRefundDispatchClaimReview
	})
	_, err = f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx, f.paymentID, id, owner, noRead)
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(_ context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		return &entity.RefundPayinEvidence{
			RefundID: id, PaymentID: f.paymentID, TransactionID: "YP-" + f.paymentID.String(),
			PaymentIntentID: payinRef, Environment: scope.Environment, OrganizationID: scope.OrganizationID,
			PayinProjectID: "test-payin", NetCents: 49000, FeesCents: 1000, GrossCents: 50000, ObservedAt: time.Now().UTC(),
		}, nil
	}))
	require.NoError(t, err)
	_, err = f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx, f.paymentID, id, owner, nil)
	require.ErrorIs(t, err, repository.ErrRefundDispatchClaimReview)
	_, err = f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx, f.paymentID, id, uuid.New(), noRead)
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	_, err = f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(func(_ context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		g := makeGuarantee(x)
		fee := int64(300)
		g.GuaranteedFeeCeilingCents = &fee
		return g, nil
	}))
	require.ErrorIs(t, err, repository.ErrRefundDispatchClaimReview)

	// Two callers read the same eligible snapshot before either can insert.
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}, 2), make(chan struct{})
	reader := refundGuaranteeReaderFunc(func(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return makeGuarantee(x), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	type result struct {
		claim *entity.RefundPayoutDispatchClaim
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			claim, err := f.uc.PrepareRefundPayoutDispatchClaimByOwner(ctx, f.paymentID, id, owner, reader)
			results <- result{claim, err}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("both contenders did not reach the guarantee reader")
		}
	}
	close(release)
	var claim *entity.RefundPayoutDispatchClaim
	failures := 0
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.err != nil {
				require.Nil(t, got.claim)
				failures++
			} else {
				require.Nil(t, claim)
				require.NotNil(t, got.claim)
				claim = got.claim
			}
		case <-ctx.Done():
			t.Fatal("concurrent claim did not finish")
		}
	}
	require.Equal(t, 1, failures)
	require.NotNil(t, claim)
	require.Equal(t, entity.RefundPayoutClaimPrepared, claim.Status)
	require.False(t, claim.DispatchAllowed)
	var count int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payout_dispatch_claims WHERE refund_id = $1", id).Scan(&count))
	require.Equal(t, 1, count)
	_, err = f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx, f.paymentID, id, owner, noRead)
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, entity.RefundPayoutClaimPrepared, view.PayoutDispatchClaimStatus)
	require.Equal(t, "payout_dispatch_claim_prepared", view.FundingBlocker)
	require.False(t, view.PayoutReadiness.DispatchAllowed)
	require.False(t, view.DispatchAllowed)

	// Neither direct SQL nor ordinary owner cancellation can release the
	// claim's money. A claim-only cancellation also fails at commit.
	_, err = sharedDB.Exec("UPDATE refund_principal_reservations SET status = 'released', released_at = NOW() WHERE refund_id = $1", id)
	require.Error(t, err)
	_, err = sharedDB.Exec("UPDATE refund_payout_dispatch_claims SET status = 'cancelled_unsubmitted' WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "requires atomic unsent refund cancellation")
	require.ErrorIs(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, id, owner), repository.ErrRefundResponsibilityReview)
	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 2200)

	// Simulate uncertainty within an actual transaction. Roll it back at
	// the end to avoid manufacturing a permanent unknown payout in CI.
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	txRepo := f.repo.WithTX(tx)
	writer, ok := txRepo.(repository.RefundPayoutDispatchClaimRepository)
	require.True(t, ok)
	uncertain, err := writer.MarkRefundPayoutSubmissionUncertain(f.ctx, f.paymentID, id, claim.ID, owner)
	require.NoError(t, err)
	require.Equal(t, entity.RefundPayoutClaimUncertain, uncertain.Status)
	require.NotNil(t, uncertain.SubmissionStartedAt)
	require.False(t, uncertain.DispatchAllowed)
	_, err = writer.MarkRefundPayoutSubmissionUncertain(f.ctx, f.paymentID, id, claim.ID, owner)
	require.ErrorIs(t, err, repository.ErrRefundDispatchUncertain)
	cancellation, ok := txRepo.(repository.RefundRequestCancellationRepository)
	require.True(t, ok)
	require.ErrorIs(t, cancellation.CancelUnsubmittedRefundRequest(f.ctx, f.paymentID, id, nil), repository.ErrRefundDispatchUncertain)
	require.NoError(t, tx.Rollback())

	var state string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM refund_payout_dispatch_claims WHERE refund_id = $1", id).Scan(&state))
	require.Equal(t, entity.RefundPayoutClaimPrepared, state)
	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 2200)
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundCancelled, view.Status)
	require.Equal(t, entity.RefundPayoutClaimCancelled, view.PayoutDispatchClaimStatus)
	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 0)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&count))
	require.Zero(t, count)
}

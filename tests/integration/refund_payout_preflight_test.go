package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type refundGuaranteeReaderFunc func(context.Context, entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error)

func (f refundGuaranteeReaderFunc) ReadRefundPayoutGuarantees(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
	return f(ctx, x)
}

type refundIndicativeReaderFunc func(context.Context, entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error)

func (f refundIndicativeReaderFunc) ReadRefundPayoutIndicativeFunding(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
	return f(ctx, x)
}

func TestRefundPayoutPreflight_ReadOnlyAndRevalidatesLocalCoverage(t *testing.T) {
	f := setupProtectedRefund(t)
	payinRef := "intent-" + uuid.NewString()
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2,
		  customer_phone = '+22671234567',
		  metadata = '{"customer_number":"71234567","payment_source":"OrangeMoneyAPI"}'::jsonb
		WHERE id = $1
	`, f.paymentID, payinRef)
	require.NoError(t, err)
	// Held escrow contributes 48000, merchant wallet covers the remaining
	// 2000 and the 200 outgoing fee cap. External debit still needs 50200.
	id, owner := requestPrincipalFixture(t, f, 0)
	t.Cleanup(func() {
		require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
		_, err := sharedDB.Exec("DELETE FROM refund_payin_observations WHERE refund_id = $1", id)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM refund_payin_evidence WHERE refund_id = $1", id)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM refund_payout_identities WHERE refund_id = $1", id)
		require.NoError(t, err)
	})
	_, err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents) VALUES ($1,2200)", f.shopID)
	require.NoError(t, err)
	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.NotNil(t, view.PayoutReadiness)
	require.False(t, view.PayoutReadiness.LocalFundingCovered)
	require.False(t, view.DispatchAllowed)

	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	scope := entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "test-org", ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY"}
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.NoError(t, err)
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.True(t, view.PayoutReadiness.LocalFundingCovered)
	require.Equal(t, entity.RefundPayinStatusMissing, view.PayoutReadiness.PayinEvidenceStatus)
	require.False(t, view.PayoutReadiness.ProviderGuaranteesVerified)
	require.False(t, view.PayoutReadiness.DispatchAllowed)

	calls := 0
	mock := func(_ context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		calls++
		require.Equal(t, id, x.Identity.RefundID)
		require.Equal(t, int64(200), x.FeeCapCents)
		require.Equal(t, int64(50200), x.MaxDebitCents)
		fee, reserved := int64(200), int64(50200)
		return &entity.RefundPayoutProviderGuarantee{
			Scope: x.Identity.Scope, LocalReference: x.Identity.LocalReference,
			Destination: x.Identity.DestNumber, Currency: entity.CurrencyXOF,
			PrincipalCents: x.Identity.AmountCents, GuaranteedFeeCeilingCents: &fee,
			ExclusivelyReservedDebitCents: &reserved,
			FeeGuaranteeID: "fake-fee-1", LiquidityGuaranteeID: "fake-reservation-1",
			ObservedAt: time.Now().UTC(), ValidUntil: time.Now().Add(time.Minute),
		}, nil
	}
	indicativeCalls := 0
	indicative := func(_ context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
		indicativeCalls++
		return &entity.RefundPayoutIndicativeFunding{
			Scope: x.Identity.Scope, LocalReference: x.Identity.LocalReference,
			PrincipalCents: x.Identity.AmountCents, ApprovedFeeCapCents: x.FeeCapCents,
			OperatorActive: true, PublishedFeeBasisPoints: 150,
			MinimumCents: 10000, MaximumCents: 200000000, ProjectBalanceCents: 50200,
			ObservedAt: time.Now().UTC(),
		}, nil
	}
	_, err = f.uc.InspectRefundPayoutIndicativeFundingByOwner(f.ctx, f.paymentID, id, owner, refundIndicativeReaderFunc(indicative))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Zero(t, indicativeCalls)
	_, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(mock))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Zero(t, calls)
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(_ context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		return &entity.RefundPayinEvidence{
			RefundID: id, PaymentID: f.paymentID, TransactionID: "YP-" + f.paymentID.String(),
			PaymentIntentID: payinRef, Environment: scope.Environment, OrganizationID: scope.OrganizationID,
			PayinProjectID: "test-payin", NetCents: 49000, FeesCents: 1000, GrossCents: 50000, ObservedAt: time.Now().UTC(),
		}, nil
	}))
	require.NoError(t, err)
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, entity.RefundPayinStatusFresh, view.PayoutReadiness.PayinEvidenceStatus)
	require.False(t, view.PayoutReadiness.DispatchAllowed)
	require.Contains(t, view.PayoutReadiness.Blockers, "provider_fee_guarantee_required")
	require.Contains(t, view.PayoutReadiness.Blockers, "provider_exclusive_liquidity_guarantee_required")
	require.Equal(t, int64(50200), *view.PayoutReadiness.MaxLocalDebitCents)

	// The provider tariff/balance are only hints. No scope, shared balance,
	// authorization or financial mutation is returned to a public route.
	diagnostic, err := f.uc.InspectRefundPayoutIndicativeFundingByOwner(f.ctx, f.paymentID, id, owner, refundIndicativeReaderFunc(indicative))
	require.NoError(t, err)
	require.True(t, diagnostic.PrincipalWithinLimits)
	require.True(t, diagnostic.BalanceCoversApprovedMaximum)
	require.False(t, diagnostic.ProviderGuaranteesVerified)
	require.False(t, diagnostic.DispatchAllowed)
	require.False(t, diagnostic.SettlementAllowed)
	require.Equal(t, 1, indicativeCalls)
	_, err = f.uc.InspectRefundPayoutIndicativeFundingByOwner(f.ctx, f.paymentID, id, uuid.New(), refundIndicativeReaderFunc(indicative))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Equal(t, 1, indicativeCalls)
	foreignScope := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err = f.uc.InspectRefundPayoutIndicativeFundingByOwner(foreignScope, f.paymentID, id, owner, refundIndicativeReaderFunc(indicative))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Equal(t, 1, indicativeCalls)
	diagnostic, err = f.uc.InspectRefundPayoutIndicativeFundingByOwner(f.ctx, f.paymentID, id, owner, refundIndicativeReaderFunc(func(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutIndicativeFunding, error) {
		_, err := sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = TRUE WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
		return indicative(ctx, x)
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Nil(t, diagnostic)
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = FALSE WHERE shop_id = $1", f.shopID)
	require.NoError(t, err)
	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 2200)
	var indicativeEntries int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&indicativeEntries))
	require.Zero(t, indicativeEntries)

	foreign := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err = f.uc.AssessRefundPayoutPreflightByOwner(foreign, f.paymentID, id, owner, refundGuaranteeReaderFunc(mock))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	_, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, uuid.New(), refundGuaranteeReaderFunc(mock))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Zero(t, calls)

	out, err := f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, nil)
	require.NoError(t, err)
	require.False(t, out.ProviderGuaranteesVerified)
	require.False(t, out.DispatchAllowed)
	out, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(mock))
	require.NoError(t, err)
	require.True(t, out.ProviderGuaranteesVerified)
	require.False(t, out.DispatchAllowed)
	require.Equal(t, 1, calls)

	out, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(func(context.Context, entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		return nil, errors.New("simulated provider timeout")
	}))
	require.NoError(t, err)
	require.False(t, out.ProviderGuaranteesVerified)
	require.False(t, out.DispatchAllowed)
	require.Contains(t, out.Blockers, "provider_guarantees_unavailable")

	// A wallet freeze during read invalidates earlier local coverage.
	out, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(func(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		_, err := sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = TRUE WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
		return mock(ctx,x)
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Nil(t, out)
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.False(t, view.PayoutReadiness.LocalFundingCovered)
	require.False(t, view.DispatchAllowed)
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = FALSE WHERE shop_id = $1", f.shopID)
	require.NoError(t, err)

	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 2200)
	// Cancellation while checking a guarantee cannot authorize an old refund.
	out, err = f.uc.AssessRefundPayoutPreflightByOwner(f.ctx, f.paymentID, id, owner, refundGuaranteeReaderFunc(func(ctx context.Context, x entity.RefundPayoutPreflightSnapshot) (*entity.RefundPayoutProviderGuarantee, error) {
		require.NoError(t, f.uc.CancelRefundRequest(ctx, f.paymentID, id))
		return mock(ctx,x)
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayoutPreflightReview)
	require.Nil(t, out)
	assertPrincipalWallet(t, f.shopID, 2200, 0, 0, 0)
	var n int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&n))
	require.Zero(t, n)
	var state string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM payment_refunds WHERE id = $1", id).Scan(&state))
	require.Equal(t, "cancelled", state)
}

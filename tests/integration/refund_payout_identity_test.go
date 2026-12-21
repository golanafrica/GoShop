package integration

import (
	"context"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundPayoutIdentity_PreparationIsDurableButNeverDispatchable(t *testing.T) {
	f := setupProtectedRefund(t)
	payinRef := "YP-test-" + uuid.NewString()
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2,
		  customer_phone = '+22671234567',
		  metadata = '{"customer_number":"71234567","payment_source":"ORANGE_MONEY"}'::jsonb
		WHERE id = $1
	`, f.paymentID, payinRef)
	require.NoError(t, err)
	id, owner := requestPrincipalFixture(t, f, 10000)
	t.Cleanup(func() {
		require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
		_, err := sharedDB.Exec("DELETE FROM refund_payout_identities WHERE refund_id = $1", id)
		require.NoError(t, err)
	})

	scope := entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "test-org", ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY"}
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.ErrorIs(t, err, repository.ErrRefundPayoutIdentityReview)
	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, uuid.New(), scope)
	require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
	foreign := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(foreign, f.paymentID, id, owner, scope)
	require.Error(t, err)

	// Even a direct Orange payment carrying Yenga-looking references and
	// metadata cannot enter the persisted Yenga evidence protocol. Restore
	// the original provider only for the independent positive fixture.
	_, err = sharedDB.Exec("UPDATE payments SET provider = 'orange_money' WHERE id = $1", f.paymentID)
	require.NoError(t, err)
	blocked, err := f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.ErrorIs(t, err, repository.ErrRefundPayoutIdentityReview)
	require.Nil(t, blocked)
	var blockedCount int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payout_identities WHERE refund_id = $1", id).Scan(&blockedCount))
	require.Zero(t, blockedCount)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&blockedCount))
	require.Zero(t, blockedCount)
	_, err = sharedDB.Exec("UPDATE payments SET provider = 'yenga_pay' WHERE id = $1", f.paymentID)
	require.NoError(t, err)

	// Missing original beneficiary must fail closed, not use customer_phone
	// or a fallback number. Restore the evidence for the positive case.
	_, err = sharedDB.Exec("UPDATE payments SET metadata = metadata - 'customer_number' WHERE id = $1", f.paymentID)
	require.NoError(t, err)
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.ErrorIs(t, err, repository.ErrRefundPayoutIdentityReview)
	_, err = sharedDB.Exec(`UPDATE payments SET metadata = metadata || '{"customer_number":"71234567"}'::jsonb WHERE id = $1`, f.paymentID)
	require.NoError(t, err)

	// Crash before commit: durable identity is not visible after rollback.
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck
	repo, ok := f.repo.WithTX(tx).(repository.RefundPayoutIdentityRepository)
	require.True(t, ok)
	_, err = repo.PrepareRefundPayoutIdentity(f.ctx, f.paymentID, id, owner, scope)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	var n int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payout_identities WHERE refund_id = $1", id).Scan(&n))
	require.Zero(t, n)

	// Concurrent replay returns one local identity and does not resubmit.
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	type result struct {
		reference *entity.RefundPayoutIdentity
		err       error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r, err := f.uc.PrepareRefundPayoutIdentityByOwner(ctx, f.paymentID, id, owner, scope)
			results <- result{reference: r, err: err}
		}()
	}
	for i := 0; i < 2; i++ {
		res := <-results
		require.NoError(t, res.err)
		require.NotNil(t, res.reference)
		require.Equal(t, entity.RefundPayoutLocalReference(id), res.reference.LocalReference)
		require.Equal(t, payinRef, res.reference.OriginalPayinRef)
		require.Equal(t, int64(10000), res.reference.AmountCents)
		require.Equal(t, "+22671234567", res.reference.DestNumber)
		require.Equal(t, scope, res.reference.Scope)
		require.Nil(t, res.reference.ProviderPayoutID)
	}
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payout_identities WHERE refund_id = $1", id).Scan(&n))
	require.Equal(t, 1, n)

	otherScope := scope
	otherScope.Environment = "production"
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, otherScope)
	require.ErrorIs(t, err, repository.ErrRefundPayoutIdentityConflict)

	// A forged external ID (even valid format) or changed recipient is
	// forbidden before dispatch and on all generic writes.
	_, err = sharedDB.Exec("UPDATE refund_payout_identities SET provider_payout_id = 'YPPO-fake' WHERE refund_id = $1", id)
	require.Error(t, err)
	_, err = sharedDB.Exec("UPDATE refund_payout_identities SET dest_number = '+22671234568' WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "immutable")
	_, err = sharedDB.Exec("DELETE FROM refund_payout_identities WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "active refund payout identity cannot be deleted")
	_, err = sharedDB.Exec("UPDATE payment_refunds SET status = 'pending' WHERE id = $1", id)
	require.ErrorContains(t, err, "refund principal is still reserved")

	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, entity.RefundPayoutLocalReference(id), view.PayoutLocalReference)
	require.Equal(t, "outgoing_fees_and_beneficiary_verification_required", view.FundingBlocker)
	require.Equal(t, entity.PaymentRefundRequested, view.Status)

	// A later different local pay-in number cannot silently change the
	// immutable candidate. It requires review, never a new identity.
	_, err = sharedDB.Exec(`UPDATE payments SET customer_phone = '+22671234568',
		  metadata = metadata || '{"customer_number":"71234568"}'::jsonb WHERE id = $1`, f.paymentID)
	require.NoError(t, err)
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.ErrorIs(t, err, repository.ErrRefundPayoutIdentityConflict)

	// Cancellation retains audit identity, releases the principal and
	// remains idempotent; a cancelled intent cannot be prepared again.
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundCancelled, view.Status)
	require.Equal(t, entity.RefundPayoutLocalReference(id), view.PayoutLocalReference)
	_, err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.Error(t, err)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&n))
	require.Zero(t, n)
	p, err := f.repo.FindByID(f.ctx, f.paymentID)
	require.NoError(t, err)
	require.Zero(t, p.RefundedAmountCents)
	require.Equal(t, entity.PaymentStatusSuccess, p.Status)
}

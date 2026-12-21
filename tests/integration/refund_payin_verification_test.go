package integration

import (
	"context"
	"testing"
	"time"

	disputeusecase "Goshop/application/usecase/dispute_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	paymentinfra "Goshop/infrastructure/payment"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	escrowinfra "Goshop/infrastructure/postgres/escrow"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Only fake read evidence is used here. No PSP request or payout is made.
type refundPayinReaderFunc func(context.Context, entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error)

func (f refundPayinReaderFunc) VerifyPayin(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
	return f(ctx, x)
}

func TestRefundPayinVerification_PostReleaseAndCancellationDuringRead(t *testing.T) {
	f := setupProtectedRefund(t)
	payinRef := "intent-" + uuid.NewString()
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2,
		  customer_phone = '+22671234567',
		  metadata = '{"customer_number":"71234567","payment_source":"OrangeMoneyAPI"}'::jsonb
		WHERE id = $1
	`, f.paymentID, payinRef)
	require.NoError(t, err)
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.NoError(t, err)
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
	_, err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents) VALUES ($1, 50200)", f.shopID)
	require.NoError(t, err)
	scope := entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "test-org", ProjectID: "test-payout", PaymentMethod: "ORANGE_MONEY"}
	calls := 0
	proof := func(_ context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		calls++
		require.Equal(t, id, x.Identity.RefundID)
		require.Equal(t, f.paymentID, x.Identity.PaymentID)
		require.Equal(t, f.shopID, x.Identity.ShopID)
		require.Equal(t, int64(50000), x.GrossCents)
		require.Equal(t, int64(1000), x.OriginalFeesCents)
		require.Equal(t, payinRef, x.Identity.OriginalPayinRef)
		return &entity.RefundPayinEvidence{RefundID: id, PaymentID: f.paymentID, TransactionID: "YP-" + f.paymentID.String(),
			PaymentIntentID: payinRef, Environment: "sandbox", OrganizationID: "test-org",
			PayinProjectID: "test-payin", NetCents: 49000, FeesCents: 1000, GrossCents: 50000, ObservedAt: time.Now().UTC()}, nil
	}
	// No identity/hold exists; verification may not create one.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(proof))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	require.Zero(t, calls)
	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	pi, err := f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx, f.paymentID, id, owner, scope)
	require.NoError(t, err)
	require.Nil(t, pi.ProviderPayoutID)
	assertPrincipalWallet(t, f.shopID, 50200, 0, 0, 50200)

	foreign := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err = f.uc.VerifyRefundPayinByOwner(foreign, f.paymentID, id, owner, refundPayinReaderFunc(proof))
	require.Error(t, err)
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, uuid.New(), refundPayinReaderFunc(proof))
	require.Error(t, err)
	require.Zero(t, calls)

	// Route the persisted Yenga identity through the read-only registry. A
	// competing scope must not reach even the injected proof reader.
	binding := paymentinfra.RefundEvidenceBinding{
		Route: entity.LegacyYengaRefundEvidenceRoute(scope, entity.CurrencyXOF),
		PayinProjectID: "test-payin", OriginalPayin: refundPayinReaderFunc(proof),
	}
	registry, err := paymentinfra.NewRefundEvidenceRegistry(binding)
	require.NoError(t, err)
	wrong := binding
	wrong.Route.Scope.ProjectID = "other-payout"
	wrongRegistry, err := paymentinfra.NewRefundEvidenceRegistry(wrong)
	require.NoError(t, err)
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, wrongRegistry.LegacyYengaReader())
	require.Error(t, err)
	require.Zero(t, calls)
	var before int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_evidence WHERE refund_id = $1", id).Scan(&before))
	require.Zero(t, before)

	got, err := f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, registry.LegacyYengaReader())
	require.NoError(t, err)
	require.Equal(t, int64(50000), got.GrossCents)
	require.Equal(t, 1, calls)
	require.False(t, got.RecordedAt.IsZero())
	var proofCount, observationCount int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_evidence WHERE refund_id = $1", id).Scan(&proofCount))
	require.Equal(t, 1, proofCount)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_observations WHERE refund_id = $1", id).Scan(&observationCount))
	require.Equal(t, 1, observationCount)
	var recorded time.Time
	require.NoError(t, sharedDB.QueryRow("SELECT recorded_at FROM refund_payin_observations WHERE refund_id = $1 AND observed_at = $2", id, got.ObservedAt).Scan(&recorded))
	require.True(t, recorded.Equal(got.RecordedAt))

	// A retry of the same successful observation is an idempotent readback.
	replayed := *got
	replayed.RecordedAt = time.Time{}
	retry, err := f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(context.Context, entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		return &replayed, nil
	}))
	require.NoError(t, err)
	require.True(t, got.RecordedAt.Equal(retry.RecordedAt))
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_observations WHERE refund_id = $1", id).Scan(&observationCount))
	require.Equal(t, 1, observationCount)

	// An observation recorded inside a rolled-back transaction must not survive.
	expectation, err := f.repo.(repository.RefundPayinVerificationRepository).LoadRefundPayinExpectation(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	newProof, err := proof(f.ctx, *expectation)
	require.NoError(t, err)
	writer := f.repo.WithTX(tx).(repository.RefundPayinEvidenceRepository)
	_, err = writer.RecordRefundPayinEvidence(f.ctx, *expectation, owner, *newProof)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_observations WHERE refund_id = $1", id).Scan(&observationCount))
	require.Equal(t, 1, observationCount)

	// A fresh, matching verification appends a new observation, not a new proof.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(proof))
	require.NoError(t, err)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_observations WHERE refund_id = $1", id).Scan(&observationCount))
	require.Equal(t, 2, observationCount)
	_, err = sharedDB.Exec("UPDATE refund_payin_evidence SET transaction_id = 'YP-tampered' WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "immutable")
	_, err = sharedDB.Exec("DELETE FROM refund_payin_observations WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "cannot be deleted")
	_, err = sharedDB.Exec("INSERT INTO refund_payin_observations (refund_id, observed_at) VALUES ($1, NOW() + interval '1 hour')", id)
	require.ErrorContains(t, err, "future dated")

	// A different canonical transaction, even with the original intent ID,
	// must not be accepted as a second proof.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		p, err := proof(ctx, x)
		p.TransactionID = "YP-conflict"
		return p, err
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)

	// A frozen wallet during the network read invalidates earlier funding.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		_, err := sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = TRUE WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
		return proof(ctx, x)
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = FALSE WHERE shop_id = $1", f.shopID)
	require.NoError(t, err)
	// A stale provider observation must not be accepted.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		p, err := proof(ctx, x)
		p.ObservedAt = time.Now().Add(-time.Hour)
		return p, err
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	// A conflicting observation is never accepted.
	_, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		p, err := proof(ctx, x)
		p.GrossCents++
		return p, err
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	// Cancel during the external read: the second DB snapshot must reject.
	got, err = f.uc.VerifyRefundPayinByOwner(f.ctx, f.paymentID, id, owner, refundPayinReaderFunc(func(ctx context.Context, x entity.RefundPayinExpectation) (*entity.RefundPayinEvidence, error) {
		require.NoError(t, f.uc.CancelRefundRequest(ctx, f.paymentID, id))
		return proof(ctx, x)
	}))
	require.ErrorIs(t, err, repository.ErrRefundPayinEvidenceReview)
	require.Nil(t, got)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_observations WHERE refund_id = $1", id).Scan(&observationCount))
	require.Equal(t, 2, observationCount)
	// Cancellation invalidates eligibility, but does not erase the historical evidence.
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_payin_evidence WHERE refund_id = $1", id).Scan(&proofCount))
	require.Equal(t, 1, proofCount)
	assertPrincipalWallet(t, f.shopID, 50200, 0, 0, 0)
	var n int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&n))
	require.Zero(t, n)
}

func TestRefundPayinVerification_LegacyYengaDisputeFailsClosed(t *testing.T) {
	f := setupProtectedRefund(t)
	_, err := sharedDB.Exec("UPDATE payments SET provider = 'yenga_pay', provider_ref = $2 WHERE id = $1", f.paymentID, "YP-"+uuid.NewString())
	require.NoError(t, err)
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'disputed' WHERE id = $1", f.escrowID)
	require.NoError(t, err)
	id, _ := requestPrincipalFixture(t, f, 0)
	var disputeID uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT dispute_id FROM refund_merchant_fault_decisions WHERE refund_id = $1", id).Scan(&disputeID))
	uc := disputeusecase.NewResolveDisputeUsecase(
		disputeinfra.NewDisputeRepositoryPostgres(sharedDB),
		escrowinfra.NewEscrowAccountRepositoryInfrastructure(sharedDB),
		nil, f.manager, nil, nil, f.repo,
	)
	// A nil registry is deliberate: the old flow must stop before consulting
	// a provider, not merely rely on the provider implementation declining.
	_, err = uc.Execute(f.ctx, &disputeusecase.ResolveDisputeRequest{DisputeID: disputeID, Resolution: "customer_wins"})
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)
	var disputeStatus, refundStatus string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM disputes WHERE id = $1", disputeID).Scan(&disputeStatus))
	require.Equal(t, "under_review", disputeStatus)
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM payment_refunds WHERE id = $1", id).Scan(&refundStatus))
	require.Equal(t, "requested", refundStatus)
}

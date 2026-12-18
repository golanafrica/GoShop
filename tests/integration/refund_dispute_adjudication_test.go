package integration

import (
	"context"
	"database/sql"
	"testing"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	disputeusecase "Goshop/application/usecase/dispute_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	escrowinfra "Goshop/infrastructure/postgres/escrow"
	walletinfra "Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func setupAdjudication(t *testing.T, postRelease bool) (protectedRefundFixture, *disputeusecase.ResolveDisputeUsecase, repository.RefundDisputeAdjudicationInput, uuid.UUID) {
	t.Helper()
	f := setupProtectedRefund(t)
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2, commission_cents = 1000
		WHERE id = $1
	`, f.paymentID, "intent-"+uuid.NewString())
	require.NoError(t, err)
	if postRelease {
		_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	} else {
		_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'disputed' WHERE id = $1", f.escrowID)
	}
	require.NoError(t, err)
	var owner uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&owner))
	adminID, disputeID := uuid.New(), uuid.New()
	_, err = sharedDB.Exec(`
		INSERT INTO users (id,email,password,role,is_active,status)
		VALUES ($1,$2,'test-only-not-a-credential','admin',TRUE,'active')
	`, adminID.String(), adminID.String()+"@example.invalid")
	require.NoError(t, err)
	_, err = sharedDB.Exec(`
		INSERT INTO disputes (id,order_id,payment_id,shop_id,initiator_id,initiator_role,reason,status)
		VALUES ($1,$2,$3,$4,$5,'merchant','test dispute','pending')
	`, disputeID, f.orderID, f.paymentID, f.shopID, owner)
	require.NoError(t, err)
	t.Cleanup(func() {
		var refundID uuid.UUID
		err := sharedDB.QueryRow("SELECT refund_id FROM refund_merchant_fault_decisions WHERE dispute_id = $1", disputeID).Scan(&refundID)
		if err == nil {
			require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, refundID))
			_, err = sharedDB.Exec("DELETE FROM refund_merchant_fault_decisions WHERE refund_id = $1", refundID)
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, sql.ErrNoRows)
		}
		_, err = sharedDB.Exec("DELETE FROM disputes WHERE id = $1", disputeID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM users WHERE id = $1", adminID.String())
		require.NoError(t, err)
	})
	uc := disputeusecase.NewResolveDisputeUsecase(
		disputeinfra.NewDisputeRepositoryPostgres(sharedDB),
		escrowinfra.NewEscrowAccountRepositoryInfrastructure(sharedDB),
		walletinfra.NewMerchantWalletRepositoryInfrastructure(sharedDB),
		walletinfra.NewWalletTransactionRepositoryInfrastructure(sharedDB),
		f.manager, f.repo, nil, nil, nil,
	)
	return f, uc, repository.RefundDisputeAdjudicationInput{
		DisputeID: disputeID, ActorID: adminID, AmountCents: 50000, OutgoingFeeCap: 200,
		Reason: "established merchant fault", FeeBasis: "approved fee ceiling",
	}, owner
}

func TestRefundDisputeAdjudication_AtomicIdempotentAndNoSettlement(t *testing.T) {
	f, uc, input, owner := setupAdjudication(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unauthorized := input
	unauthorized.ActorID = owner
	_, err := uc.AdjudicateMerchantFaultRefund(ctx, unauthorized)
	require.ErrorIs(t, err, repository.ErrRefundAdminRequired)
	_, err = uc.GetMerchantFaultRefundAdjudication(ctx, input.DisputeID, owner)
	require.ErrorIs(t, err, repository.ErrRefundAdminRequired)
	partial := input
	partial.AmountCents = 10000
	_, err = uc.AdjudicateMerchantFaultRefund(ctx, partial)
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)

	// A crash after the database decision but before commit leaves neither
	// the intent nor its order marker nor the adjudication visible.
	tx, err := f.manager.BeginTx(ctx)
	require.NoError(t, err)
	r := f.repo.WithTX(tx).(repository.RefundDisputeAdjudicationRepository)
	_, err = r.AdjudicateRefundDispute(ctx, input)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	var count int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM payment_refunds WHERE payment_id = $1", f.paymentID).Scan(&count))
	require.Zero(t, count)
	var hold uuid.NullUUID
	require.NoError(t, sharedDB.QueryRow("SELECT refund_hold_id FROM orders WHERE id = $1", f.orderID).Scan(&hold))
	require.False(t, hold.Valid)
	_, err = uc.GetMerchantFaultRefundAdjudication(ctx, input.DisputeID, input.ActorID)
	require.ErrorIs(t, err, repository.ErrRefundAdjudicationNotFound)

	type result struct {
		out *repository.RefundDisputeAdjudication
		err error
	}
	ch := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			out, err := uc.AdjudicateMerchantFaultRefund(ctx, input)
			ch <- result{out, err}
		}()
	}
	first, second := <-ch, <-ch
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	require.Equal(t, first.out, second.out)
	require.Equal(t, entity.DisputeStatusUnderReview, first.out.DisputeStatus)
	require.Equal(t, entity.PaymentRefundRequested, first.out.RefundStatus)
	require.Equal(t, "customer_wins", first.out.Resolution)
	require.False(t, first.out.DispatchAllowed)
	require.Equal(t, f.paymentID, first.out.PaymentID)
	require.Equal(t, f.shopID, first.out.ShopID)
	require.Equal(t, input.ActorID, first.out.DecidedBy)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM payment_refunds WHERE payment_id = $1", f.paymentID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, sharedDB.QueryRow("SELECT refund_hold_id FROM orders WHERE id = $1", f.orderID).Scan(&hold))
	require.True(t, hold.Valid)
	require.Equal(t, first.out.RefundID, hold.UUID)
	read, err := uc.GetMerchantFaultRefundAdjudication(ctx, input.DisputeID, input.ActorID)
	require.NoError(t, err)
	require.Equal(t, first.out, read)

	changed := input
	changed.Reason = "different decision"
	_, err = uc.AdjudicateMerchantFaultRefund(ctx, changed)
	require.ErrorIs(t, err, repository.ErrRefundFaultDecisionConflict)
	for _, status := range []string{"resolved_merchant", "resolved_customer", "cancelled"} {
		_, err = sharedDB.Exec("UPDATE disputes SET status = $2 WHERE id = $1", input.DisputeID, status)
		require.ErrorContains(t, err, "adjudicated dispute requires confirmed refund settlement")
	}
	_, err = uc.Execute(f.ctx, &disputeusecase.ResolveDisputeRequest{DisputeID: input.DisputeID, Resolution: "merchant_wins", ResolverID: input.ActorID})
	require.Error(t, err)
	_, err = uc.Execute(f.ctx, &disputeusecase.ResolveDisputeRequest{DisputeID: input.DisputeID, Resolution: "customer_wins", ResolverID: input.ActorID})
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&count))
	require.Zero(t, count)
	p, err := f.repo.FindByID(f.ctx, f.paymentID)
	require.NoError(t, err)
	require.Zero(t, p.RefundedAmountCents)
	require.Equal(t, int64(1000), p.CommissionCents)
	require.ErrorIs(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, first.out.RefundID, owner), repository.ErrRefundResponsibilityReview)
}

func TestRefundDisputeAdjudication_PostReleaseAdoptsExactExistingRequest(t *testing.T) {
	f, uc, input, _ := setupAdjudication(t, true)
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(),
	})
	require.NoError(t, err)
	out, err := uc.AdjudicateMerchantFaultRefund(context.Background(), input)
	require.NoError(t, err)
	require.Equal(t, resp.RefundRequestID, out.RefundID.String())
	require.False(t, out.DispatchAllowed)
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, out.RefundID))
	_, err = uc.AdjudicateMerchantFaultRefund(context.Background(), input)
	require.ErrorIs(t, err, repository.ErrRefundFaultDecisionConflict)
	read, err := uc.GetMerchantFaultRefundAdjudication(context.Background(), input.DisputeID, input.ActorID)
	require.NoError(t, err)
	require.Equal(t, entity.PaymentRefundCancelled, read.RefundStatus)
	require.False(t, read.DispatchAllowed)
}

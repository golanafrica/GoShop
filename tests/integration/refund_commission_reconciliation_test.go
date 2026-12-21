package integration

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	platformrevenue "Goshop/infrastructure/postgres/platform_revenue_repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func assertCommissionReviewFence(t *testing.T, v *entity.RefundCommissionReconciliation) {
	t.Helper()
	require.True(t, v.SandboxOnly)
	require.True(t, v.ManualReviewRequired)
	require.False(t, v.TreasuryVerified)
	require.False(t, v.CommissionCreditAllowed)
	require.False(t, v.SettlementAllowed)
	require.False(t, v.RetryAllowed)
	require.False(t, v.ReleaseAllowed)
	require.Zero(t, v.CommissionDeltaCents)
	require.Equal(t, int64(1000), v.RetainedCommissionCents)
}

func assertRefundCommissionReconciliation(t *testing.T, f protectedRefundFixture, refundID, debitID, recreditID uuid.UUID, escrowStatus string, walletBalance int64) {
	t.Helper()
	reader, ok := f.repo.(repository.RefundCommissionReconciliationReader)
	require.True(t, ok)
	load := func(r repository.RefundCommissionReconciliationReader, batch uuid.UUID) *entity.RefundCommissionReconciliation {
		v, err := r.LoadRefundCommissionReconciliation(f.ctx, f.paymentID, refundID, batch)
		require.NoError(t, err)
		assertCommissionReviewFence(t, v)
		require.Equal(t, f.shopID, v.ShopID)
		require.Equal(t, f.escrowID, v.EscrowID)
		return v
	}
	debit := load(reader, debitID)
	recredit := load(reader, recreditID)
	require.Equal(t, escrowStatus, debit.OriginalEscrowStatus)
	require.True(t, debit.SourceIdentityMatches)
	require.True(t, debit.WalletReserveMatches)
	require.False(t, debit.WalletLedgerMatches) // Fixture balance seeded without real ledger.
	require.Zero(t, debit.RevenueCount)
	require.Zero(t, debit.WalletMarkerCount)
	require.Zero(t, debit.MatchedLocalCommissionCents)
	require.True(t, recredit.ReversesBatchID.Valid)
	require.Equal(t, debitID, recredit.ReversesBatchID.UUID)
	require.Equal(t, debit.RecordedAt, recredit.OriginalDebitRecordedAt)
	require.Equal(t, debit.RecognitionStatus, recredit.RecognitionStatus)
	if escrowStatus == "released" {
		require.Equal(t, "released_commission_evidence_missing_review_required", debit.RecognitionStatus)
	} else {
		require.Equal(t, "held_no_local_posting_observed", debit.RecognitionStatus)
	}
	foreign := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err := reader.LoadRefundCommissionReconciliation(foreign, f.paymentID, refundID, debitID)
	require.ErrorIs(t, err, repository.ErrRefundSettlementRehearsalReview)
	for _, ids := range [][3]uuid.UUID{{uuid.New(),refundID,debitID},{f.paymentID,uuid.New(),debitID},{f.paymentID,refundID,uuid.New()}} {
		_, err = reader.LoadRefundCommissionReconciliation(f.ctx, ids[0], ids[1], ids[2])
		require.ErrorIs(t, err, repository.ErrRefundSettlementRehearsalReview)
	}
	for _, q := range []string{
		"UPDATE refund_commission_reconciliation SET matched_local_commission_cents=1000 WHERE batch_id=$1",
		"DELETE FROM refund_commission_reconciliation WHERE batch_id=$1",
		"INSERT INTO refund_commission_reconciliation(batch_id) VALUES ($1)",
	} {
		_, err = sharedDB.Exec(q, debitID)
		require.Error(t, err)
	}

	// Simulate legacy/current local evidence in an isolated transaction.
	// These rows never represent a real payment, and all are rolled back.
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	txReader, ok := f.repo.WithTX(tx).(repository.RefundCommissionReconciliationReader)
	require.True(t, ok)
	exec := func(q string, args ...interface{}) {
		t.Helper()
		_, err := tx.ExecContext(f.ctx, q, args...)
		require.NoError(t, err)
	}
	oldTime := debit.RecordedAt.Add(-time.Minute)
	proofID := uuid.New()
	exec("INSERT INTO delivery_proofs(id,order_id,escrow_status,created_at) VALUES ($1,$2,'released',$3)", proofID, f.orderID, oldTime)
	if escrowStatus != "released" {
		// An asserted payment status without an actual posting is not proof.
		exec("UPDATE payments SET commission_status='collected',commission_collected_at=$2 WHERE id=$1", f.paymentID, oldTime)
		v := load(txReader, debitID)
		require.True(t, v.PaymentClaimsCollected)
		require.Equal(t, "held_commission_conflict_review_required", v.RecognitionStatus)
		require.Zero(t, v.MatchedLocalCommissionCents)
		require.NoError(t, tx.Rollback())
		return
	}

	// A flag alone does not establish recognition.
	exec("UPDATE payments SET commission_status='collected',commission_collected_at=$2 WHERE id=$1", f.paymentID, oldTime)
	v := load(txReader, debitID)
	require.True(t, v.PaymentClaimsCollected)
	require.Equal(t, "claimed_collected_without_match_review_required", v.RecognitionStatus)
	require.Zero(t, v.MatchedLocalCommissionCents)
	exec("UPDATE payments SET commission_status='pending',commission_collected_at=NULL WHERE id=$1", f.paymentID)

	// A canonical credit, without merchant marker, still is not a match.
	exec(`INSERT INTO platform_revenue_transactions(transaction_type,amount_cents,reference_type,reference_id,created_at)
	      VALUES ('commission_collected',1000,'escrow_auto_release_commission',$1,$2)`, proofID, oldTime)
	v = load(txReader, debitID)
	require.Equal(t, int64(1), v.ExactRevenueCount)
	require.Equal(t, "released_commission_evidence_missing_review_required", v.RecognitionStatus)
	require.Zero(t, v.MatchedLocalCommissionCents)

	// A legacy marker lacking gross cannot prove the release, even if net equals it.
	markerID := uuid.New()
	exec(`INSERT INTO wallet_transactions(id,shop_id,transaction_type,amount_cents,balance_after_cents,
		reference_type,reference_id,status,created_at)
		VALUES ($1,$2,'sale_credit',48000,48000,'escrow_auto_release',$3,'completed',$4)`, markerID, f.shopID, proofID.String(), oldTime)
	v = load(txReader, debitID)
	require.Equal(t, "conflicting_local_posting_review_required", v.RecognitionStatus)
	require.Zero(t, v.ExactWalletMarkerCount)
	require.Zero(t, v.MatchedLocalCommissionCents)
	exec("UPDATE wallet_transactions SET gross_amount_cents=47000 WHERE id=$1", markerID)
	v = load(txReader, debitID)
	require.Zero(t, v.ExactWalletMarkerCount)
	exec("UPDATE wallet_transactions SET gross_amount_cents=48000,amount_cents=48001 WHERE id=$1", markerID)
	v = load(txReader, debitID)
	require.Zero(t, v.ExactWalletMarkerCount)

	// Full debt sweep is allowed: net zero still has an explicit gross.
	exec("UPDATE wallet_transactions SET gross_amount_cents=48000,amount_cents=0,balance_after_cents=0 WHERE id=$1", markerID)
	exec(`INSERT INTO wallet_transactions(shop_id,transaction_type,amount_cents,balance_after_cents,status,created_at)
	        VALUES ($1,'deposit',$2,$2,'completed',$3)`, f.shopID, walletBalance, oldTime)
	v = load(txReader, debitID)
	require.Equal(t, "released_local_commission_posting_matched", v.RecognitionStatus)
	require.Equal(t, int64(1000), v.MatchedLocalCommissionCents)
	require.Equal(t, int64(1), v.ExactWalletMarkerCount)
	require.True(t, v.WalletLedgerMatches)
	require.True(t, v.WalletReserveMatches)
	require.False(t, v.PaymentClaimsCollected) // payment marker is not authoritative.
	var accountCount, unknownCount int
	require.NoError(t, tx.QueryRowContext(f.ctx,"SELECT count(*) FROM platform_revenue_accounts").Scan(&accountCount))
	require.NoError(t, tx.QueryRowContext(f.ctx,"SELECT count(*) FROM platform_revenue_transactions WHERE transaction_type<>'commission_collected' OR amount_cents<=0").Scan(&unknownCount))
	if accountCount == 0 {
		exec("INSERT INTO platform_revenue_accounts(balance_cents,total_collected_cents) VALUES (0,0)")
		accountCount = 1
	}
	if accountCount == 1 && unknownCount == 0 {
		// Adjust only the isolated test fixture to model a matching global ledger.
		exec("UPDATE platform_revenue_accounts SET balance_cents=(SELECT COALESCE(sum(amount_cents),0)::bigint FROM platform_revenue_transactions),total_collected_cents=(SELECT COALESCE(sum(amount_cents),0)::bigint FROM platform_revenue_transactions)")
		require.True(t, load(txReader,debitID).PlatformLedgerMatches)
		exec("UPDATE platform_revenue_accounts SET balance_cents=balance_cents+1")
		require.False(t, load(txReader,debitID).PlatformLedgerMatches)
	} else {
		require.False(t, load(txReader,debitID).PlatformLedgerMatches)
	}
	reverse := load(txReader, recreditID)
	require.Equal(t, v.RecognitionStatus, reverse.RecognitionStatus)
	require.Equal(t, v.MatchedLocalCommissionCents, reverse.MatchedLocalCommissionCents)
	require.Zero(t, reverse.CommissionDeltaCents)

	// Late-created or different-tenant markers do not retroactively prove the debit.
	lateTime := debit.RecordedAt.Add(time.Microsecond)
	require.True(t, recredit.RecordedAt.After(lateTime))
	exec("UPDATE wallet_transactions SET created_at=$2 WHERE id=$1", markerID, lateTime)
	require.Zero(t, load(txReader, debitID).ExactWalletMarkerCount)
	require.Zero(t, load(txReader, recreditID).ExactWalletMarkerCount)
	// Both use the original debit cutoff, not the later recredit timestamp.
	exec("UPDATE wallet_transactions SET created_at=$2 WHERE id=$1", markerID, oldTime)
	foreignShop := uuid.MustParse(createTestShop(t))
	exec("UPDATE wallet_transactions SET shop_id=$2 WHERE id=$1", markerID, foreignShop)
	require.Equal(t, "conflicting_local_posting_review_required", load(txReader, debitID).RecognitionStatus)
	exec("UPDATE wallet_transactions SET shop_id=$2 WHERE id=$1", markerID, f.shopID)

	// Extra legacy alias/adjustment evidence is ambiguous, even if amounts net out.
	exec(`INSERT INTO platform_revenue_transactions(transaction_type,amount_cents,reference_type,reference_id,created_at)
	        VALUES ('refund_adjustment',-1000,'order',$1,$2)`, f.orderID, oldTime)
	v = load(txReader, debitID)
	require.Equal(t, "duplicate_or_ambiguous_postings_review_required", v.RecognitionStatus)
	require.Zero(t, v.MatchedLocalCommissionCents)
	require.False(t, v.PlatformLedgerMatches)
	require.NoError(t, tx.Rollback())
	// No lasting accounting changes from the diagnostic or the rollback.
	v = load(reader, debitID)
	require.Zero(t, v.RevenueCount)
	require.Zero(t, v.WalletMarkerCount)
	require.Zero(t, v.MatchedLocalCommissionCents)
	assertPrincipalWallet(t, f.shopID, walletBalance, 0, 0, walletBalance)
}

func TestPlatformEscrowCommissionPostingFence(t *testing.T) {
	ctx := context.Background()
	tx, err := sharedDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	ref := uuid.New()
	revenue := platformrevenue.NewPlatformRevenueRepositoryPostgres(sharedDB).WithTx(tx)
	var before, after int64
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT COALESCE(sum(balance_cents),0)::bigint FROM platform_revenue_accounts").Scan(&before))
	require.NoError(t, revenue.CreditRevenue(ctx, 1234, "escrow_auto_release_commission", ref.String()))
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT COALESCE(sum(balance_cents),0)::bigint FROM platform_revenue_accounts").Scan(&after))
	require.Equal(t, before+1234, after)
	var count int
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT count(*) FROM platform_escrow_commission_posting_fences WHERE reference_id=$1", ref).Scan(&count))
	require.Equal(t, 1, count)
	tryConflict := func(action func() error) {
		t.Helper()
		_, err := tx.ExecContext(ctx, "SAVEPOINT commission_conflict")
		require.NoError(t, err)
		require.Error(t, action())
		_, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT commission_conflict")
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT commission_conflict")
		require.NoError(t, err)
	}
	for _, typ := range []string{"escrow_auto_release_commission", "escrow_auto_release"} {
		tryConflict(func() error { return revenue.CreditRevenue(ctx, 1234, typ, ref.String()) })
		tryConflict(func() error { return revenue.CreditRevenue(ctx, 1235, typ, ref.String()) })
	}
	for _, q := range []string{
		"UPDATE platform_revenue_transactions SET amount_cents=999 WHERE reference_id=$1",
		"DELETE FROM platform_revenue_transactions WHERE reference_id=$1",
		"DELETE FROM platform_escrow_commission_posting_fences WHERE reference_id=$1",
	} {
		tryConflict(func() error { _, err := tx.ExecContext(ctx, q, ref); return err })
	}
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT count(*) FROM platform_revenue_transactions WHERE reference_id=$1", ref).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT COALESCE(sum(balance_cents),0)::bigint FROM platform_revenue_accounts").Scan(&after))
	require.Equal(t, before+1234, after)

	// Legacy evidence with another reference type is not a valid replay:
	// fail closed rather than credit the account or reconstruct history.
	legacy := uuid.New()
	_, err = tx.ExecContext(ctx, "INSERT INTO platform_revenue_transactions(transaction_type,amount_cents,reference_type,reference_id) VALUES ('commission_collected',1234,'legacy_order',$1)", legacy)
	require.NoError(t, err)
	tryConflict(func() error { return revenue.CreditRevenue(ctx, 1234, "escrow_auto_release_commission", legacy.String()) })
	require.NoError(t, tx.QueryRowContext(ctx, "SELECT count(*) FROM platform_escrow_commission_posting_fences WHERE reference_id=$1", legacy).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, tx.Rollback())
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM platform_escrow_commission_posting_fences WHERE reference_id=$1", ref).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM platform_revenue_transactions WHERE reference_id=$1", ref).Scan(&count))
	require.Zero(t, count)
}

func TestPlatformEscrowCommissionFenceConcurrentRollback(t *testing.T) {
	ctx := context.Background()
	first, err := sharedDB.BeginTx(ctx,nil)
	require.NoError(t,err)
	defer first.Rollback()
	ref := uuid.New()
	insert := func(tx *sql.Tx) error {
		_,err := tx.ExecContext(ctx,"INSERT INTO platform_revenue_transactions(transaction_type,amount_cents,reference_type,reference_id) VALUES ('commission_collected',100,'escrow_auto_release_commission',$1)",ref)
		return err
	}
	require.NoError(t,insert(first))
	second,err := sharedDB.BeginTx(ctx,nil)
	require.NoError(t,err)
	defer second.Rollback()
	_,err = second.ExecContext(ctx,"SET LOCAL lock_timeout='150ms'")
	require.NoError(t,err)
	require.Error(t,insert(second))
	require.NoError(t,second.Rollback())
	require.NoError(t,first.Rollback())
	// Rollback leaves no phantom fence: a new attempt can proceed, then roll back.
	third,err := sharedDB.BeginTx(ctx,nil)
	require.NoError(t,err)
	defer third.Rollback()
	require.NoError(t,insert(third))
	require.NoError(t,third.Rollback())
	var n int
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM platform_escrow_commission_posting_fences WHERE reference_id=$1",ref).Scan(&n))
	require.Zero(t,n)
}

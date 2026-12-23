package integration

import (
	"context"
	"testing"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	walletinfra "Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func requestPrincipalFixture(t *testing.T, f protectedRefundFixture, amount int64, retainUncertain ...bool) (uuid.UUID, uuid.UUID) {
	t.Helper()
	_, err := sharedDB.Exec("UPDATE payments SET commission_cents = 1000 WHERE id = $1", f.paymentID)
	require.NoError(t, err)
	var owner uuid.UUID
	require.NoError(t, sharedDB.QueryRow("SELECT owner_id FROM shops WHERE id = $1", f.shopID).Scan(&owner))
	resp, err := f.uc.Execute(f.ctx, &paymentdto.RefundPaymentRequest{
		PaymentID: f.paymentID.String(), IdempotencyKey: uuid.NewString(), AmountCents: amount,
	})
	require.NoError(t, err)
	id := uuid.MustParse(resp.RefundRequestID)
	adminID, disputeID := uuid.New(), uuid.New()
	t.Cleanup(func() {
		if len(retainUncertain) > 0 && retainUncertain[0] && hasUncertainRefundFixture(t, f.paymentID) {
			return
		}
		var status string
		require.NoError(t, sharedDB.QueryRow("SELECT status FROM payment_refunds WHERE id = $1", id).Scan(&status))
		if status == "requested" {
			require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
		}
		_, err := sharedDB.Exec("DELETE FROM refund_principal_reservations WHERE refund_id = $1 AND status = 'released'", id)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM refund_merchant_fault_decisions WHERE refund_id = $1", id)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM disputes WHERE id = $1", disputeID)
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM users WHERE id = $1", adminID.String())
		require.NoError(t, err)
		_, err = sharedDB.Exec("DELETE FROM merchant_wallets WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
	})

	// An unadjudicated request remains manual and cannot reserve funds.
	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.ErrorIs(t, err, repository.ErrRefundResponsibilityReview)
	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, "responsibility_review_required", view.FundingBlocker)
	require.Nil(t, view.FundingQuote)
	_, err = sharedDB.Exec(`
		INSERT INTO users (id,email,password,role,is_active,status)
		VALUES ($1,$2,'test-only-not-a-credential','admin',TRUE,'active')
	`, adminID.String(), adminID.String()+"@example.invalid")
	require.NoError(t, err)
	_, err = sharedDB.Exec(`
		INSERT INTO disputes (id,order_id,payment_id,shop_id,initiator_id,initiator_role,reason,status)
		VALUES ($1,$2,$3,$4,$5,'merchant','test dispute','under_review')
	`, disputeID, f.orderID, f.paymentID, f.shopID, owner)
	require.NoError(t, err)
	feeCap := int64(0)
	approvedAmount := amount
	if amount == 0 {
		feeCap = 200
		approvedAmount = 50000
	}
	decision := entity.RefundMerchantFaultDecision{RefundID: id, PaymentID: f.paymentID, DisputeID: disputeID,
		DecidedBy: owner, AmountCents: approvedAmount, Reason: "test established merchant fault", FeeBasis: "test explicit fee ceiling", OutgoingFeeCap: feeCap}
	_, err = f.uc.RecordRefundMerchantFaultDecision(f.ctx, decision)
	require.ErrorIs(t, err, repository.ErrRefundAdminRequired)
	decision.DecidedBy = adminID
	d, err := f.uc.RecordRefundMerchantFaultDecision(f.ctx, decision)
	require.NoError(t, err)
	require.Equal(t, feeCap, d.OutgoingFeeCap)
	replay, err := f.uc.RecordRefundMerchantFaultDecision(f.ctx, decision)
	require.NoError(t, err)
	require.Equal(t, d.DecidedAt, replay.DecidedAt)
	decision.OutgoingFeeCap++
	_, err = f.uc.RecordRefundMerchantFaultDecision(f.ctx, decision)
	require.ErrorIs(t, err, repository.ErrRefundFaultDecisionConflict)
	require.ErrorIs(t, f.uc.CancelRefundRequestByOwner(f.ctx, f.paymentID, id, owner), repository.ErrRefundResponsibilityReview)
	return id, owner
}

func assertPrincipalWallet(t *testing.T, shopID uuid.UUID, balance, held, debt, reserved int64) {
	t.Helper()
	var b, h, d, r int64
	require.NoError(t, sharedDB.QueryRow(`
		SELECT balance_cents, held_cents, debt_cents, refund_reserved_cents FROM merchant_wallets WHERE shop_id = $1
	`, shopID).Scan(&b, &h, &d, &r))
	require.Equal(t, balance, b)
	require.Equal(t, held, h)
	require.Equal(t, debt, d)
	require.Equal(t, reserved, r)
}

func TestRefundPrincipal_AtomicOwnerReservationAndCancellation(t *testing.T) {
	f := setupProtectedRefund(t)
	id, owner := requestPrincipalFixture(t, f, 0)
	_, err := sharedDB.Exec(`
		INSERT INTO merchant_wallets (shop_id, balance_cents, held_cents, debt_cents)
		VALUES ($1, 10000, 9000, 500)
	`, f.shopID)
	require.NoError(t, err)

	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, uuid.New())
	require.ErrorIs(t, err, repository.ErrRefundOwnerRequired)
	_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
	require.ErrorIs(t, err, repository.ErrRefundPrincipalInsufficient)
	assertPrincipalWallet(t, f.shopID, 10000, 9000, 500, 0)
	var n int
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_principal_reservations WHERE refund_id = $1", id).Scan(&n))
	require.Zero(t, n)

	_, err = sharedDB.Exec("UPDATE merchant_wallets SET balance_cents = 11700 WHERE shop_id = $1", f.shopID)
	require.NoError(t, err)

	// Simulate a crash/rollback after writing the reservation and wallet hold.
	tx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	repo, ok := f.repo.WithTX(tx).(repository.RefundPrincipalReservationRepository)
	require.True(t, ok)
	_, err = repo.ReserveRefundPrincipal(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 0)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_principal_reservations WHERE refund_id = $1", id).Scan(&n))
	require.Zero(t, n)

	// Concurrent requests serialize on payment/order/refund and must hold once.
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	type result struct {
		r   *entity.RefundPrincipalReservation
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r, err := f.uc.ReserveRefundPrincipalByOwner(ctx, f.paymentID, id, owner)
			results <- result{r: r, err: err}
		}()
	}
	for i := 0; i < 2; i++ {
		res := <-results
		require.NoError(t, res.err)
		require.NotNil(t, res.r)
		require.Equal(t, int64(50000), res.r.PrincipalCents)
		require.Equal(t, int64(48000), res.r.EscrowContributionCents)
		require.Equal(t, int64(2000), res.r.MerchantHoldCents)
		require.Zero(t, res.r.CommissionReversalCents)
		require.Equal(t, int64(200), res.r.MerchantFeeHoldCents)
	}
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 2200)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM refund_principal_reservations WHERE refund_id = $1", id).Scan(&n))
	require.Equal(t, 1, n)

	view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
	require.NoError(t, err)
	require.Equal(t, int64(50000), view.PrincipalReservedCents)
	require.Equal(t, int64(2000), view.PrincipalMerchantReservedCents)
	require.Equal(t, int64(48000), view.PrincipalEscrowReservedCents)
	require.Nil(t, view.FundingQuote)
	require.True(t, view.MerchantFaultConfirmed)
	require.Equal(t, int64(200), view.OutgoingFeeReservedCents)
	require.Equal(t, "outgoing_fees_and_provider_verification_required", view.FundingBlocker)

	// Real repository readers and debit usecase must see the reservation,
	// not merely rely on the database CHECK after attempting a debit.
	walletRepo := walletinfra.NewMerchantWalletRepositoryInfrastructure(sharedDB)

	// ✅ CORRECTION : f.shopID (uuid.UUID) au lieu de f.shopID.String()
	wallet, err := walletRepo.FindByShopID(f.ctx, f.shopID)
	require.NoError(t, err)
	require.Equal(t, int64(2200), wallet.RefundReservedCents)
	require.Zero(t, wallet.AvailableCents())

	// ✅ CORRECTION : f.shopID (uuid.UUID) au lieu de f.shopID.String()
	snapshot, err := walletRepo.GetReconciliationSnapshot(f.ctx, f.shopID)
	require.NoError(t, err)
	require.Equal(t, int64(9000), snapshot.WalletHeld)
	require.Equal(t, int64(2200), snapshot.WalletRefundReserved)

	stale := *wallet
	stale.RefundReservedCents = 0
	require.Error(t, walletRepo.Update(f.ctx, &stale))
	require.Error(t, walletRepo.UpdateAdmin(f.ctx, &stale))

	debitUC := walletusecase.NewDebitWalletUsecase(walletRepo, walletinfra.NewWalletTransactionRepositoryInfrastructure(sharedDB), f.manager)
	_, err = debitUC.Execute(f.ctx, &walletusecase.DebitWalletRequest{
		ShopID: f.shopID.String(), AmountCents: 1, TransactionType: entity.WalletTxPayout,
	})
	require.ErrorContains(t, err, "insufficient available balance")
	_, err = debitUC.Execute(f.ctx, &walletusecase.DebitWalletRequest{
		ShopID: f.shopID.String(), AmountCents: 501, TransactionType: entity.WalletTxCommissionDebit, AllowNegative: true,
	})
	require.ErrorContains(t, err, "refund-reserved")
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 2200)

	// A locked admin read and a legitimate ordinary update preserve the
	// independent counter; rollback leaves both accounting pools intact.
	readTx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	defer readTx.Rollback() //nolint:errcheck
	lockedRepo := walletRepo.WithTX(readTx)

	// ✅ CORRECTION : f.shopID (uuid.UUID) au lieu de f.shopID.String()
	locked, err := lockedRepo.FindByShopIDForUpdateAdmin(f.ctx, f.shopID)
	require.NoError(t, err)
	require.Equal(t, int64(2200), locked.RefundReservedCents)
	require.NoError(t, locked.Debit(500))
	require.NoError(t, lockedRepo.UpdateAdmin(f.ctx, locked))
	require.NoError(t, readTx.Rollback())
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 2200)

	// Direct/stale balance and refund state writes cannot consume the hold.
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET balance_cents = 9999 WHERE shop_id = $1", f.shopID)
	require.Error(t, err)
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET refund_reserved_cents = 0 WHERE shop_id = $1", f.shopID)
	require.ErrorContains(t, err, "refund principal counter mismatch")
	_, err = sharedDB.Exec("DELETE FROM merchant_wallets WHERE shop_id = $1", f.shopID)
	require.ErrorContains(t, err, "reserved refund principal cannot be deleted")
	_, err = sharedDB.Exec("INSERT INTO refund_principal_reservations SELECT * FROM refund_principal_reservations WHERE refund_id = $1 ON CONFLICT DO NOTHING", id)
	require.NoError(t, err)
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 2200)
	_, err = sharedDB.Exec("UPDATE payment_refunds SET status = 'pending' WHERE id = $1", id)
	require.ErrorContains(t, err, "refund principal is still reserved")
	_, err = sharedDB.Exec("UPDATE refund_principal_reservations SET status = 'released', released_at = NOW() WHERE refund_id = $1", id)
	require.ErrorContains(t, err, "refund principal release requires cancellation")
	_, err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
	require.ErrorContains(t, err, "protected by an unresolved refund")
	assertPrincipalWallet(t, f.shopID, 11700, 9000, 500, 2200)

	// An unrelated ordinary hold release leaves the separate refund pool intact.
	_, err = sharedDB.Exec("UPDATE merchant_wallets SET held_cents = 8500 WHERE shop_id = $1", f.shopID)
	require.NoError(t, err)
	assertPrincipalWallet(t, f.shopID, 11700, 8500, 500, 2200)

	cancelTx, err := f.manager.BeginTx(f.ctx)
	require.NoError(t, err)
	cr, ok := f.repo.WithTX(cancelTx).(repository.RefundRequestCancellationRepository)
	require.True(t, ok)
	require.NoError(t, cr.CancelUnsubmittedRefundRequest(f.ctx, f.paymentID, id, nil))
	require.NoError(t, cancelTx.Rollback())
	assertPrincipalWallet(t, f.shopID, 11700, 8500, 500, 2200)

	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	assertPrincipalWallet(t, f.shopID, 11700, 8500, 500, 0)

	// ✅ CORRECTION : f.shopID (uuid.UUID) au lieu de f.shopID.String()
	wallet, err = walletRepo.FindByShopID(f.ctx, f.shopID)
	require.NoError(t, err)
	require.Zero(t, wallet.RefundReservedCents)
	require.Equal(t, int64(2700), wallet.AvailableCents())
	var status string
	require.NoError(t, sharedDB.QueryRow("SELECT status FROM refund_principal_reservations WHERE refund_id = $1", id).Scan(&status))
	require.Equal(t, "released", status)
	require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&n))
	require.Zero(t, n)
	p, err := f.repo.FindByID(f.ctx, f.paymentID)
	require.NoError(t, err)
	require.Equal(t, int64(0), p.RefundedAmountCents)
	require.Equal(t, entity.PaymentStatusSuccess, p.Status)
}

func TestRefundPrincipal_EscrowOnlyAndReleasedEscrow(t *testing.T) {
	t.Run("escrow only requires no wallet", func(t *testing.T) {
		f := setupProtectedRefund(t)
		id, owner := requestPrincipalFixture(t, f, 10000)
		r, err := f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
		require.NoError(t, err)
		require.Equal(t, int64(10000), r.EscrowContributionCents)
		require.Zero(t, r.MerchantHoldCents)
		require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
	})
	t.Run("released escrow requires entire principal and fee cap from wallet", func(t *testing.T) {
		f := setupProtectedRefund(t)
		_, err := sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1", f.escrowID)
		require.NoError(t, err)
		id, owner := requestPrincipalFixture(t, f, 0)
		_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
		require.ErrorIs(t, err, repository.ErrRefundPrincipalInsufficient)
		_, err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents,held_cents,debt_cents) VALUES ($1, 51799, 1000, 600)", f.shopID)
		require.NoError(t, err)
		_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
		require.ErrorIs(t, err, repository.ErrRefundPrincipalInsufficient)
		assertPrincipalWallet(t, f.shopID, 51799, 1000, 600, 0)
		view, err := f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
		require.NoError(t, err)
		require.True(t, view.EscrowAlreadyReleased)
		require.Equal(t, "merchant_funds_required", view.FundingBlocker)
		require.Equal(t, int64(1), view.FundingQuote.MerchantShortfallCents)

		_, err = sharedDB.Exec("UPDATE merchant_wallets SET balance_cents = 51800 WHERE shop_id = $1", f.shopID)
		require.NoError(t, err)
		tx, err := f.manager.BeginTx(f.ctx)
		require.NoError(t, err)
		repo, ok := f.repo.WithTX(tx).(repository.RefundPrincipalReservationRepository)
		require.True(t, ok)
		r, err := repo.ReserveRefundPrincipal(f.ctx, f.paymentID, id, owner)
		require.NoError(t, err)
		require.True(t, r.EscrowAlreadyReleased)
		require.NoError(t, tx.Rollback())
		assertPrincipalWallet(t, f.shopID, 51800, 1000, 600, 0)

		// Two concurrency attempts reserve the exact amount only once.
		ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
		defer cancel()
		type result struct {
			r   *entity.RefundPrincipalReservation
			err error
		}
		results := make(chan result, 2)
		for i := 0; i < 2; i++ {
			go func() {
				r, err := f.uc.ReserveRefundPrincipalByOwner(ctx, f.paymentID, id, owner)
				results <- result{r, err}
			}()
		}
		for i := 0; i < 2; i++ {
			res := <-results
			require.NoError(t, res.err)
			require.True(t, res.r.EscrowAlreadyReleased)
			require.Zero(t, res.r.EscrowContributionCents)
			require.Equal(t, int64(50000), res.r.MerchantHoldCents)
			require.Equal(t, int64(200), res.r.MerchantFeeHoldCents)
			require.Zero(t, res.r.CommissionReversalCents)
		}
		assertPrincipalWallet(t, f.shopID, 51800, 1000, 600, 50200)
		view, err = f.uc.GetRefundRequest(f.ctx, f.paymentID, id, owner)
		require.NoError(t, err)
		require.True(t, view.EscrowAlreadyReleased)
		require.Equal(t, int64(50000), view.PrincipalMerchantReservedCents)
		require.Zero(t, view.PrincipalEscrowReservedCents)
		require.Equal(t, int64(200), view.OutgoingFeeReservedCents)
		require.Nil(t, view.FundingQuote)
		_, err = sharedDB.Exec("UPDATE refund_principal_reservations SET escrow_already_released = FALSE WHERE refund_id = $1", id)
		require.Error(t, err)
		require.NoError(t, f.uc.CancelRefundRequest(f.ctx, f.paymentID, id))
		assertPrincipalWallet(t, f.shopID, 51800, 1000, 600, 0)
		var count int
		require.NoError(t, sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1", f.shopID).Scan(&count))
		require.Zero(t, count)
	})
	t.Run("inconsistent released amount remains under review", func(t *testing.T) {
		f := setupProtectedRefund(t)
		_, err := sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 47000 WHERE id = $1", f.escrowID)
		require.NoError(t, err)
		id, owner := requestPrincipalFixture(t, f, 0)
		_, err = f.uc.ReserveRefundPrincipalByOwner(f.ctx, f.paymentID, id, owner)
		require.ErrorIs(t, err, repository.ErrRefundPrincipalReview)
	})
}

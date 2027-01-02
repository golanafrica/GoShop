package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/application/scheduler"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	"Goshop/infrastructure/postgres/installment"
	"Goshop/infrastructure/postgres/order"
	"Goshop/infrastructure/postgres/payment"
	"Goshop/infrastructure/postgres/shop"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	"Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type v623ShopFixture struct {
	userID     uuid.UUID
	shopID     uuid.UUID
	customerID uuid.UUID
	productID  uuid.UUID
	orderID    uuid.UUID
	ctx        context.Context
}

func setupV623ShopFixture(t *testing.T, orderStatus string, orderTotal int64) v623ShopFixture {
	t.Helper()
	require.NotNil(t, sharedDB, "sharedDB must be initialized")

	userID := uuid.New()
	shopID := uuid.New()
	customerID := uuid.New()
	productID := uuid.New()
	orderID := uuid.New()

	t.Cleanup(func() {
		_, _ = sharedDB.Exec(`DELETE FROM disputes WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM installment_payment_allocations WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM wallet_transactions WHERE shop_id = $1`, shopID)
		_, _ = sharedDB.Exec(`DELETE FROM merchant_wallets WHERE shop_id = $1`, shopID)
		_, _ = sharedDB.Exec(`DELETE FROM installment_escrow_reservations WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM order_installments WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM payments WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM order_items WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM orders WHERE id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM products WHERE id = $1`, productID)
		_, _ = sharedDB.Exec(`DELETE FROM customers WHERE id = $1`, customerID)
		_, _ = sharedDB.Exec(`DELETE FROM shops WHERE id = $1`, shopID)
		_, _ = sharedDB.Exec(`DELETE FROM users WHERE id = $1`, userID)
	})

	_, err := sharedDB.Exec(`
		INSERT INTO users (id, email, password, created_at, updated_at)
		VALUES ($1, $2, $3, NOW(), NOW())
	`, userID, "v623-owner-"+userID.String()[:8]+"@example.com", "hashed-password-not-used")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO shops (id, name, slug, owner_id, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, true, NOW(), NOW())
	`, shopID, "V623 Test Shop", "v623-"+shopID.String()[:8], userID)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO customers (id, shop_id, first_name, last_name, phone, email, kyc_level, created_at, updated_at)
		VALUES ($1, $2, 'Test', 'Customer', $3, $4, 'verified', NOW(), NOW())
	`, customerID, shopID, "+22670"+shopID.String()[:6], "v623-cust-"+customerID.String()[:8]+"@example.com")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO products (id, shop_id, name, price_cents, stock, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, 10, NOW(), NOW())
	`, productID, shopID, "V623 Test Product")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'cash_on_delivery', NOW(), NOW())
	`, orderID, customerID, shopID, orderTotal, orderStatus)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO merchant_wallets (
			shop_id, balance_cents, held_cents, debt_cents,
			max_negative_balance_cents,
			total_sales_cents, total_commissions_cents, total_payouts_cents,
			created_at, updated_at
		) VALUES ($1, 0, 0, 0, 0, 0, 0, 0, NOW(), NOW())
	`, shopID)
	require.NoError(t, err)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	return v623ShopFixture{
		userID:     userID,
		shopID:     shopID,
		customerID: customerID,
		productID:  productID,
		orderID:    orderID,
		ctx:        ctx,
	}
}

func createV623SuccessPayment(
	t *testing.T,
	paymentRepo repository.PaymentRepository,
	ctx context.Context,
	shopID, orderID uuid.UUID,
	amountCents int64,
	providerRef string, trancheNum int,
) *entity.Payment {
	t.Helper()
	now := time.Now()
	p, err := entity.NewPayment(shopID, orderID, entity.PaymentProvider("yenga_pay"), amountCents)
	require.NoError(t, err)
	p.Status = entity.PaymentStatusSuccess
	p.CompletedAt = &now
	p.ProviderRef = &providerRef
	p.Version = 1
	refType := "installment"
	var refID string; require.NoError(t, sharedDB.QueryRow("SELECT id FROM order_installments WHERE order_id = $1 AND tranche_number = $2", orderID, trancheNum).Scan(&refID))
	p.ReferenceType = &refType
	p.ReferenceID = &refID
	require.NoError(t, paymentRepo.Create(ctx, p))
	return p
}

func TestV623_InstallmentProofAndLedgerReconciliation(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)

	for i := 1; i <= 2; i++ {
		_, err := sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
		`, uuid.New(), fx.orderID, i)
		require.NoError(t, err)
	}

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
	disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)

	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager,
		installmentRepo,
		walletRepo,
		orderRepo,
		nil,
	).
		WithUnitOfWork(txManager).
		WithEscrowReservationRepo(escrowResRepo).
		WithPaymentRepo(paymentRepo).
		WithAllocationRepo(allocRepo).
		WithRequirePaymentProof(true).
		WithTxnRepo(walletTxnRepo).
		WithRequireLedger(true)

	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager,
		orderRepo,
		walletRepo,
		nil,
	).
		WithTxnRepo(walletTxnRepo).
		WithInstallmentRepo(installmentRepo).
		WithEscrowReservationRepo(escrowResRepo).
		WithUnitOfWork(txManager).
		WithDisputeRepo(disputeRepo)
	if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
		releaseUC = releaseUC.WithRefundGuard(guard)
	}

	// Sans preuve de paiement confirmée -> ErrInstallmentPaymentProofRequired
	err := processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  "YP-V623-MISSING-" + uuid.NewString(),
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentProofRequired), "expected ErrInstallmentPaymentProofRequired, got: %v", err)

	var balanceCents, heldCents, totalSalesCents, totalCommissionsCents int64
	var txnCount, allocCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents, total_sales_cents, total_commissions_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents, &heldCents, &totalSalesCents, &totalCommissionsCents))
	require.Equal(t, int64(0), balanceCents)
	require.Equal(t, int64(0), heldCents)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount))
	require.Equal(t, 0, txnCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 0, allocCount)

	// Paiement tranche 1 avec preuve vérifiée
	ref1 := "YP-V623-T1-" + uuid.NewString()
	p1 := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref1, 1)

	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  ref1,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   p1.ID.String(),
	})
	require.NoError(t, err)

	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents, total_sales_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents, &heldCents, &totalSalesCents))
	require.Equal(t, int64(5000), balanceCents)
	require.Equal(t, int64(5000), heldCents)
	require.Equal(t, int64(5000), totalSalesCents)

	var txnType string
	var txnAmount, txnBalanceAfter int64
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount))
	require.Equal(t, 1, txnCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT transaction_type, amount_cents, balance_after_cents FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnType, &txnAmount, &txnBalanceAfter))
	require.Equal(t, "sale_credit", txnType)
	require.Equal(t, int64(5000), txnAmount)
	require.Equal(t, int64(5000), txnBalanceAfter)

	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 1, allocCount)

	// Unicité d'allocation (V622-07) : réutiliser p1 pour la tranche 2 -> ErrInstallmentPaymentConflict
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  2,
		PaymentRef:  ref1,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   p1.ID.String(),
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentConflict), "expected ErrInstallmentPaymentConflict, got: %v", err)
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents))
	require.Equal(t, int64(5000), balanceCents)

	// Idempotence stricte (V622-07) : mêmes PaymentRef et AmountCents -> nil
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  ref1,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   p1.ID.String(),
	})
	require.NoError(t, err)
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents))
	require.Equal(t, int64(5000), balanceCents)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount))
	require.Equal(t, 1, txnCount)

	// Idempotence stricte : PaymentRef différent -> ErrInstallmentPaymentConflict
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  "YP-V623-T1-DIFF-" + uuid.NewString(),
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   p1.ID.String(),
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentConflict), "expected ErrInstallmentPaymentConflict, got: %v", err)

	// Paiement tranche 2 avec preuve vérifiée
	ref2 := "YP-V623-T2-" + uuid.NewString()
	p2 := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref2, 2)

	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  2,
		PaymentRef:  ref2,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   p2.ID.String(),
	})
	require.NoError(t, err)

	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents, total_sales_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents, &heldCents, &totalSalesCents))
	require.Equal(t, int64(10000), balanceCents)
	require.Equal(t, int64(10000), heldCents)
	require.Equal(t, int64(10000), totalSalesCents)

	var saleCreditCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1 AND transaction_type = 'sale_credit'`, fx.shopID).Scan(&saleCreditCount))
	require.Equal(t, 2, saleCreditCount)

	// Libération escrow
	resp, err := releaseUC.Execute(fx.ctx, fx.orderID.String())
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, int64(500), resp.CommissionCents)
	require.Equal(t, int64(9500), resp.NetMerchantCents)

	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents, total_sales_cents, total_commissions_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents, &heldCents, &totalSalesCents, &totalCommissionsCents))
	require.Equal(t, int64(9500), balanceCents)
	require.Equal(t, int64(0), heldCents)
	require.Equal(t, int64(10000), totalSalesCents)
	require.Equal(t, int64(500), totalCommissionsCents)

	// Rapprochement exact SQL du ledger
	var ledgerSum int64
	var ledgerCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COALESCE(SUM(amount_cents), 0), COUNT(*) FROM wallet_transactions WHERE shop_id = $1 AND status = 'completed'`, fx.shopID).Scan(&ledgerSum, &ledgerCount))
	require.Equal(t, balanceCents, ledgerSum)
	require.Equal(t, int64(9500), ledgerSum)
	require.Equal(t, 3, ledgerCount)

	// Répéter releaseUC.Execute -> erreur (déjà libéré) et count reste 3
	_, err = releaseUC.Execute(fx.ctx, fx.orderID.String())
	require.Error(t, err)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1 AND status = 'completed'`, fx.shopID).Scan(&ledgerCount))
	require.Equal(t, 3, ledgerCount)
}

func TestV623_EscrowPendingExcludedFromCommissionCollection(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	now := time.Now()
	providerRef := "YP-V623-ESCROW-PENDING-" + uuid.NewString()
	p, err := entity.NewPayment(fx.shopID, fx.orderID, entity.PaymentProvider("yenga_pay"), 10000)
	require.NoError(t, err)
	p.Status = entity.PaymentStatusSuccess
	p.CommissionStatus = entity.CommissionStatusPending
	p.CompletedAt = &now
	p.ProviderRef = &providerRef
	p.Metadata = map[string]interface{}{"escrow_pending": true}
	p.Version = 1
	require.NoError(t, paymentRepo.Create(fx.ctx, p))

	candidates, err := paymentRepo.FindCompletedWithoutCommission(fx.ctx, 200)
	require.NoError(t, err)
	for _, c := range candidates {
		require.NotEqual(t, p.ID, c.ID, "payment with escrow_pending=true must not be returned by FindCompletedWithoutCommission")
	}

	err = paymentRepo.UpdateCommissionStatus(fx.ctx, p.ID.String(), entity.CommissionStatusCollected, 500)
	require.Error(t, err)

	var commStatus string
	require.NoError(t, sharedDB.QueryRow(`SELECT commission_status FROM payments WHERE id = $1`, p.ID).Scan(&commStatus))
	require.Equal(t, string(entity.CommissionStatusPending), commStatus)
}

func TestV623_ReleaseBlockedByDisputeOrRefundInTransaction(t *testing.T) {
	t.Run("Dispute", func(t *testing.T) {
		fx := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)

		for i := 1; i <= 2; i++ {
			_, err := sharedDB.Exec(`
				INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
				VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
			`, uuid.New(), fx.orderID, i)
			require.NoError(t, err)
		}

		txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
		orderRepo := order.NewOrderPostgresInfra(sharedDB)
		walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
		walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
		installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
		escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
		allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
		paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
		disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)

		processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
			txManager, installmentRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(txManager).
			WithEscrowReservationRepo(escrowResRepo).
			WithPaymentRepo(paymentRepo).
			WithAllocationRepo(allocRepo).
			WithRequirePaymentProof(true).
			WithTxnRepo(walletTxnRepo).
			WithRequireLedger(true)

		releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
			txManager, orderRepo, walletRepo, nil,
		).WithTxnRepo(walletTxnRepo).
			WithInstallmentRepo(installmentRepo).
			WithEscrowReservationRepo(escrowResRepo).
			WithUnitOfWork(txManager).
			WithDisputeRepo(disputeRepo)
		if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
			releaseUC = releaseUC.WithRefundGuard(guard)
		}

		var firstPaymentID uuid.UUID
		for tranche := 1; tranche <= 2; tranche++ {
			ref := "YP-V623-DISP-" + uuid.NewString()
			p := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref, tranche)
			if tranche == 1 {
				firstPaymentID = p.ID
			}
			require.NoError(t, processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
				OrderID:     fx.orderID.String(),
				TrancheNum:  tranche,
				PaymentRef:  ref,
				AmountCents: 5000,
				ShopID:      fx.shopID.String(),
				PaymentID:   p.ID.String(),
			}))
		}

		_, err := sharedDB.Exec(`
			INSERT INTO disputes (
				id, order_id, shop_id, payment_id, initiator_id, initiator_role,
				reason, status, resolution_notes, created_at, updated_at
			) VALUES ($1, $2, $3, $4, $5, 'customer', 'item_not_received', 'pending', '', NOW(), NOW())
		`, uuid.New(), fx.orderID, fx.shopID, firstPaymentID, fx.customerID)
		require.NoError(t, err)

		_, err = releaseUC.Execute(fx.ctx, fx.orderID.String())
		require.Error(t, err)
		require.True(t, errors.Is(err, repository.ErrInstallmentReleaseBlockedByDispute), "expected ErrInstallmentReleaseBlockedByDispute, got: %v", err)

		var heldCents int64
		require.NoError(t, sharedDB.QueryRow(`SELECT held_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldCents))
		require.Equal(t, int64(10000), heldCents)

		var releasedAt *time.Time
		require.NoError(t, sharedDB.QueryRow(`SELECT released_at FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&releasedAt))
		require.Nil(t, releasedAt)
	})

	t.Run("Refund", func(t *testing.T) {
		fx := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)

		for i := 1; i <= 2; i++ {
			_, err := sharedDB.Exec(`
				INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
				VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
			`, uuid.New(), fx.orderID, i)
			require.NoError(t, err)
		}

		txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
		orderRepo := order.NewOrderPostgresInfra(sharedDB)
		walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
		walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
		installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
		escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
		allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
		paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
		disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)

		processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
			txManager, installmentRepo, walletRepo, orderRepo, nil,
		).WithUnitOfWork(txManager).
			WithEscrowReservationRepo(escrowResRepo).
			WithPaymentRepo(paymentRepo).
			WithAllocationRepo(allocRepo).
			WithRequirePaymentProof(true).
			WithTxnRepo(walletTxnRepo).
			WithRequireLedger(true)

		releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
			txManager, orderRepo, walletRepo, nil,
		).WithTxnRepo(walletTxnRepo).
			WithInstallmentRepo(installmentRepo).
			WithEscrowReservationRepo(escrowResRepo).
			WithUnitOfWork(txManager).
			WithDisputeRepo(disputeRepo)
		if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
			releaseUC = releaseUC.WithRefundGuard(guard)
		}

		var firstPaymentID uuid.UUID
		for tranche := 1; tranche <= 2; tranche++ {
			ref := "YP-V623-REF-" + uuid.NewString()
			p := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref, tranche)
			if tranche == 1 {
				firstPaymentID = p.ID
			}
			require.NoError(t, processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
				OrderID:     fx.orderID.String(),
				TrancheNum:  tranche,
				PaymentRef:  ref,
				AmountCents: 5000,
				ShopID:      fx.shopID.String(),
				PaymentID:   p.ID.String(),
			}))
		}

		_, err := sharedDB.Exec(`UPDATE payments SET refunded_amount_cents = 5000 WHERE id = $1`, firstPaymentID)
		require.NoError(t, err)

		_, err = releaseUC.Execute(fx.ctx, fx.orderID.String())
		require.Error(t, err)
		require.True(t, errors.Is(err, repository.ErrInstallmentReleaseBlockedByRefund), "expected ErrInstallmentReleaseBlockedByRefund, got: %v", err)

		var heldCents int64
		require.NoError(t, sharedDB.QueryRow(`SELECT held_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldCents))
		require.Equal(t, int64(10000), heldCents)

		var releasedAt *time.Time
		require.NoError(t, sharedDB.QueryRow(`SELECT released_at FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&releasedAt))
		require.Nil(t, releasedAt)
	})
}

func TestV623_MultiTenantTwoShopsIndependentBalancesAndIsolation(t *testing.T) {
	fxA := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)
	fxB := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 20000)

	_, err := sharedDB.Exec(`UPDATE orders SET delivered_at = NOW() - INTERVAL '40 days', installment_release_delay_days = 7 WHERE id IN ($1, $2)`, fxA.orderID, fxB.orderID)
	require.NoError(t, err)

	for i := 1; i <= 2; i++ {
		_, err = sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
		`, uuid.New(), fxA.orderID, i)
		require.NoError(t, err)

		_, err = sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 10000, NOW(), 'pending', NOW())
		`, uuid.New(), fxB.orderID, i)
		require.NoError(t, err)
	}

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
	disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)

	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager, installmentRepo, walletRepo, orderRepo, nil,
	).WithUnitOfWork(txManager).
		WithEscrowReservationRepo(escrowResRepo).
		WithPaymentRepo(paymentRepo).
		WithAllocationRepo(allocRepo).
		WithRequirePaymentProof(true).
		WithTxnRepo(walletTxnRepo).
		WithRequireLedger(true)

	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager, orderRepo, walletRepo, nil,
	).WithTxnRepo(walletTxnRepo).
		WithInstallmentRepo(installmentRepo).
		WithEscrowReservationRepo(escrowResRepo).
		WithUnitOfWork(txManager).
		WithDisputeRepo(disputeRepo)
	if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
		releaseUC = releaseUC.WithRefundGuard(guard)
	}

	for tranche := 1; tranche <= 2; tranche++ {
		refA := "YP-V623-MT-A-" + uuid.NewString()
		pA := createV623SuccessPayment(t, paymentRepo, fxA.ctx, fxA.shopID, fxA.orderID, 5000, refA, tranche)
		require.NoError(t, processUC.Execute(fxA.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fxA.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  refA,
			AmountCents: 5000,
			ShopID:      fxA.shopID.String(),
			PaymentID:   pA.ID.String(),
		}))

		refB := "YP-V623-MT-B-" + uuid.NewString()
		pB := createV623SuccessPayment(t, paymentRepo, fxB.ctx, fxB.shopID, fxB.orderID, 10000, refB, tranche)
		require.NoError(t, processUC.Execute(fxB.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fxB.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  refB,
			AmountCents: 10000,
			ShopID:      fxB.shopID.String(),
			PaymentID:   pB.ID.String(),
		}))
	}

	sched := scheduler.NewInstallmentAutoReleaseScheduler(
		orderRepo,
		installmentRepo,
		disputeRepo,
		releaseUC,
		nil,
		zerolog.Nop(),
	).WithShopRepo(shopRepo)

	summary, err := sched.RunAutoReleaseWithSummary(context.Background())
	require.NoError(t, err)
	require.GreaterOrEqual(t, summary.ShopsProcessed, 2)
	require.GreaterOrEqual(t, summary.ReleasedCount, 2)
	require.Equal(t, 0, summary.ShopFailures)

	var balA, heldA, sumA int64
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents FROM merchant_wallets WHERE shop_id = $1`, fxA.shopID).Scan(&balA, &heldA))
	require.Equal(t, int64(9500), balA)
	require.Equal(t, int64(0), heldA)
	require.NoError(t, sharedDB.QueryRow(`SELECT COALESCE(SUM(amount_cents), 0) FROM wallet_transactions WHERE shop_id = $1 AND status = 'completed'`, fxA.shopID).Scan(&sumA))
	require.Equal(t, int64(9500), sumA)

	var balB, heldB, sumB int64
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents FROM merchant_wallets WHERE shop_id = $1`, fxB.shopID).Scan(&balB, &heldB))
	require.Equal(t, int64(19000), balB)
	require.Equal(t, int64(0), heldB)
	require.NoError(t, sharedDB.QueryRow(`SELECT COALESCE(SUM(amount_cents), 0) FROM wallet_transactions WHERE shop_id = $1 AND status = 'completed'`, fxB.shopID).Scan(&sumB))
	require.Equal(t, int64(19000), sumB)
}

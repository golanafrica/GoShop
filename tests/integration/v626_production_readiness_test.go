package integration

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	appscheduler "Goshop/application/scheduler"
	disputeusecase "Goshop/application/usecase/dispute_usecase"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	"Goshop/infrastructure/postgres/escrow"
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

// TestV626_AutoReleaseSchedulerReconcilesTwoShopsWithoutInitialTenant (V625-01)
func TestV626_AutoReleaseSchedulerReconcilesTwoShopsWithoutInitialTenant(t *testing.T) {
	fxA := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)
	fxB := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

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

	ensureTranche1Amount := func(orderID uuid.UUID) int64 {
		var amt int64
		err := sharedDB.QueryRow(`SELECT amount_cents FROM order_installments WHERE order_id = $1 AND tranche_number = 1`, orderID).Scan(&amt)
		if errors.Is(err, sql.ErrNoRows) {
			amt = 10000
			_, err = sharedDB.Exec(`
				INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
				VALUES ($1, $2, 1, $3, NOW(), 'pending', NOW())
			`, uuid.New(), orderID, amt)
			require.NoError(t, err)
			return amt
		}
		require.NoError(t, err)
		return amt
	}

	amtA := ensureTranche1Amount(fxA.orderID)
	amtB := ensureTranche1Amount(fxB.orderID)

	refA := "YP-V626-RECON-A-" + uuid.NewString()
	pA := createV623SuccessPayment(t, paymentRepo, fxA.ctx, fxA.shopID, fxA.orderID, amtA, refA, 1)

	refB := "YP-V626-RECON-B-" + uuid.NewString()
	pB := createV623SuccessPayment(t, paymentRepo, fxB.ctx, fxB.shopID, fxB.orderID, amtB, refB, 1)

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

	reconcileUC := installmentusecase.NewReconcileInstallmentPaymentsUsecase(
		allocRepo,
		installmentRepo,
		processUC,
	)

	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager,
		orderRepo,
		walletRepo,
		nil,
	).
		WithTxnRepo(walletTxnRepo).
		WithInstallmentRepo(installmentRepo).
		WithEscrowReservationRepo(escrowResRepo).
		WithDisputeRepo(disputeRepo)
	if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
		releaseUC = releaseUC.WithRefundGuard(guard)
	}

	scheduler := appscheduler.NewInstallmentAutoReleaseScheduler(
		orderRepo,
		installmentRepo,
		disputeRepo,
		releaseUC,
		nil,
		zerolog.Nop(),
	).
		WithShopRepo(shopRepo).
		WithPaymentReconciler(reconcileUC)

	_, err := scheduler.RunAutoReleaseWithSummary(context.Background())
	require.NoError(t, err)

	verifyShop := func(label string, shopID, orderID, paymentID uuid.UUID, expectedAmt int64) {
		var trancheStatus string
		var allocCount int
		var heldCents int64

		require.NoError(t, sharedDB.QueryRow(`SELECT status FROM order_installments WHERE order_id = $1 AND tranche_number = 1`, orderID).Scan(&trancheStatus), label)
		require.Equal(t, string(entity.InstallmentPaid), trancheStatus, label)

		require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE payment_id = $1`, paymentID).Scan(&allocCount), label)
		require.Equal(t, 1, allocCount, label)

		require.NoError(t, sharedDB.QueryRow(`SELECT held_cents FROM merchant_wallets WHERE shop_id = $1`, shopID).Scan(&heldCents), label)
		require.Equal(t, expectedAmt, heldCents, label)
	}

	verifyShop("shopA", fxA.shopID, fxA.orderID, pA.ID, amtA)
	verifyShop("shopB", fxB.shopID, fxB.orderID, pB.ID, amtB)
}

// TestV626_ResolveInstallmentDisputeMerchantWinsReleasesOnce (V625-02)
func TestV626_ResolveInstallmentDisputeMerchantWinsReleasesOnce(t *testing.T) {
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
	escrowRepo := escrow.NewEscrowAccountRepositoryInfrastructure(sharedDB)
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

	for tranche := 1; tranche <= 2; tranche++ {
		ref := "YP-V626-DISP-" + uuid.NewString()
		p := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref, tranche)
		require.NoError(t, processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fx.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  ref,
			AmountCents: 5000,
			ShopID:      fx.shopID.String(),
			PaymentID:   p.ID.String(),
			Provider:    "yenga_pay",
		}))
	}

	var escrowCount, reservationCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM escrow_accounts WHERE order_id = $1`, fx.orderID).Scan(&escrowCount))
	require.Equal(t, 0, escrowCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&reservationCount))
	require.GreaterOrEqual(t, reservationCount, 1)

	openDisputeUC := disputeusecase.NewOpenDisputeUsecase(
		disputeRepo,
		orderRepo,
		escrowRepo,
		txManager,
	).
		WithInstallmentEscrowReader(escrowResRepo).
		WithUnitOfWork(txManager)

	dispute, err := openDisputeUC.Execute(fx.ctx, &disputeusecase.OpenDisputeRequest{
		OrderID:       fx.orderID.String(),
		ShopID:        fx.shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "Produit non conforme (V625-02)",
	})
	require.NoError(t, err)
	require.NotNil(t, dispute)

	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager,
		orderRepo,
		walletRepo,
		nil,
	).
		WithTxnRepo(walletTxnRepo).
		WithInstallmentRepo(installmentRepo).
		WithEscrowReservationRepo(escrowResRepo).
		WithDisputeRepo(disputeRepo)
	if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
		releaseUC = releaseUC.WithRefundGuard(guard)
	}

	_, err = releaseUC.Execute(fx.ctx, fx.orderID.String())
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentReleaseBlockedByDispute), "expected ErrInstallmentReleaseBlockedByDispute, got: %v", err)

	resolveDisputeUC := disputeusecase.NewResolveDisputeUsecase(
		disputeRepo,
		escrowRepo,
		nil,
		txManager,
		orderRepo,
		nil,
		paymentRepo,
	).
		WithUnitOfWork(txManager).
		WithInstallmentEscrow(escrowResRepo, releaseUC)

	resolved, err := resolveDisputeUC.Execute(fx.ctx, &disputeusecase.ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "V626 merchant wins resolution test",
		ResolverID: uuid.New(),
	})
	require.NoError(t, err)
	require.NotNil(t, resolved)
	require.Equal(t, entity.DisputeStatusResolvedMerchant, resolved.Status)

	var heldCents, balanceCents int64
	require.NoError(t, sharedDB.QueryRow(`SELECT held_cents, balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldCents, &balanceCents))
	require.Equal(t, int64(0), heldCents)
	require.Equal(t, int64(9500), balanceCents)

	var commissionDebitCount int
	require.NoError(t, sharedDB.QueryRow(`
		SELECT COUNT(*) FROM wallet_transactions
		WHERE shop_id = $1
		  AND transaction_type = 'commission_debit'
		  AND reference_id = $2
	`, fx.shopID, fx.orderID.String()).Scan(&commissionDebitCount))
	require.Equal(t, 1, commissionDebitCount)

	_, err = resolveDisputeUC.Execute(fx.ctx, &disputeusecase.ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "V626 replay attempt",
		ResolverID: uuid.New(),
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, disputeusecase.ErrDisputeAlreadyResolved), "expected ErrDisputeAlreadyResolved, got: %v", err)

	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents))
	require.Equal(t, int64(9500), balanceCents)
}

// TestV626_InitiatePaymentRejectsBelowMinFCFAOnRealPostgres (V625-07)
func TestV626_InitiatePaymentRejectsBelowMinFCFAOnRealPostgres(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 5000)

	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	escrowRepo := escrow.NewEscrowAccountRepositoryInfrastructure(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	fakeProvider := newV625FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	registry := newV625FakePaymentRegistry(fakeProvider)

	_, err := paymentusecase.NewInitiatePaymentUsecase(
		paymentRepo,
		orderRepo,
		registry,
		nil,
		escrowRepo,
	).
		WithMinAmountCents(entity.DefaultMinProviderAmountCents).
		Execute(fx.ctx, &paymentdto.InitiatePaymentRequest{
			OrderID:     fx.orderID.String(),
			Provider:    entity.PaymentProvider("yenga_pay"),
			PhoneNumber: "+22670000000",
		})
	require.Error(t, err)
	require.Equal(t, int64(0), fakeProvider.initCalls.Load())

	var paymentCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM payments WHERE order_id = $1`, fx.orderID).Scan(&paymentCount))
	require.Equal(t, 0, paymentCount)
}

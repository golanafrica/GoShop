package integration

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"Goshop/application/scheduler"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	orderusecase "Goshop/application/usecase/order_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	escrowinfra "Goshop/infrastructure/postgres/escrow"
	"Goshop/infrastructure/postgres/installment"
	"Goshop/infrastructure/postgres/order"
	"Goshop/infrastructure/postgres/payment"
	"Goshop/infrastructure/postgres/product"
	"Goshop/infrastructure/postgres/shop"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	"Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type v622ShopFixture struct {
	userID     uuid.UUID
	shopID     uuid.UUID
	customerID uuid.UUID
	productID  uuid.UUID
	orderID    uuid.UUID
	ctx        context.Context
}

func setupV622ShopFixture(t *testing.T, orderStatus string, orderTotal int64, productStock int) v622ShopFixture {
	t.Helper()
	require.NotNil(t, sharedDB, "sharedDB must be initialized")

	userID := uuid.New()
	shopID := uuid.New()
	customerID := uuid.New()
	productID := uuid.New()
	orderID := uuid.New()

	t.Cleanup(func() {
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
	`, userID, "v622-owner-"+userID.String()[:8]+"@example.com", "hashed-password-not-used")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO shops (id, name, slug, owner_id, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, true, NOW(), NOW())
	`, shopID, "V622 Test Shop", "v622-"+shopID.String()[:8], userID)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO customers (id, shop_id, first_name, last_name, phone, email, kyc_level, created_at, updated_at)
		VALUES ($1, $2, 'Test', 'Customer', $3, $4, 'verified', NOW(), NOW())
	`, customerID, shopID, "+22670"+shopID.String()[:6], "v622-cust-"+customerID.String()[:8]+"@example.com")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO products (id, shop_id, name, price_cents, stock, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, $4, NOW(), NOW())
	`, productID, shopID, "V622 Test Product", productStock)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'cash_on_delivery', NOW(), NOW())
	`, orderID, customerID, shopID, orderTotal, orderStatus)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO order_items (order_id, product_id, quantity, price_cents, subtotal_cents)
		VALUES ($1, $2, 2, 10000, 20000)
	`, orderID, productID)
	require.NoError(t, err)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	return v622ShopFixture{
		userID:     userID,
		shopID:     shopID,
		customerID: customerID,
		productID:  productID,
		orderID:    orderID,
		ctx:        ctx,
	}
}

// H03-R1 résiduel : annulations concurrentes d'une commande ne doivent restaurer le stock qu'une seule fois.
func TestV622_ConcurrentOrderCancelRestoresStockOnce(t *testing.T) {
	fx := setupV622ShopFixture(t, string(entity.OrderStatusPendingConfirmation), 20000, 10)

	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	productRepo := product.NewProductRepositoryInfrastructure(sharedDB)
	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	cancelUC := orderusecase.NewCancelOrderUsecase(orderRepo, productRepo, nil, txManager).WithUnitOfWork(txManager)

	startCh := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, errCount atomic.Int64
	errs := make([]error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			_, err := cancelUC.Execute(fx.ctx, fx.orderID.String())
			errs[idx] = err
			if err == nil {
				okCount.Add(1)
			} else {
				errCount.Add(1)
			}
		}(i)
	}
	close(startCh)
	wg.Wait()

	require.Equal(t, int64(1), okCount.Load(), "expected exactly 1 cancel success, errs=%v", errs)
	require.Equal(t, int64(1), errCount.Load(), "expected exactly 1 cancel failure, errs=%v", errs)

	var finalStock int
	err := sharedDB.QueryRow(`SELECT stock FROM products WHERE id = $1`, fx.productID).Scan(&finalStock)
	require.NoError(t, err)
	require.Equal(t, 12, finalStock, "stock must be restored once (10 + 2 = 12, never 14)")

	var status string
	err = sharedDB.QueryRow(`SELECT status FROM orders WHERE id = $1`, fx.orderID).Scan(&status)
	require.NoError(t, err)
	require.Equal(t, string(entity.OrderStatusCancelled), status)

	err = orderRepo.UpdateStatusIfCurrent(
		fx.ctx,
		fx.orderID,
		string(entity.OrderStatusCancelled),
		string(entity.OrderStatusPending),
		string(entity.OrderStatusPendingConfirmation),
	)
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrOrderStatusConflict), "expected ErrOrderStatusConflict, got: %v", err)
}

// P1-02 : un paiement tardif ne peut pas réactiver une commande déjà annulée.
func TestV622_LatePaymentCannotReactivateCancelledOrder(t *testing.T) {
	fx := setupV622ShopFixture(t, string(entity.OrderStatusCancelled), 20000, 10)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)

	err := orderRepo.UpdateStatusIfCurrent(
		fx.ctx,
		fx.orderID,
		string(entity.OrderStatusConfirmed),
		string(entity.OrderStatusPending),
		string(entity.OrderStatusPendingConfirmation),
		string(entity.OrderStatusConfirmed),
	)
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrOrderStatusConflict), "expected ErrOrderStatusConflict, got: %v", err)

	var status string
	err = sharedDB.QueryRow(`SELECT status FROM orders WHERE id = $1`, fx.orderID).Scan(&status)
	require.NoError(t, err)
	require.Equal(t, string(entity.OrderStatusCancelled), status)

	orderID2 := uuid.New()
	t.Cleanup(func() {
		_, _ = sharedDB.Exec(`DELETE FROM orders WHERE id = $1`, orderID2)
	})
	_, err = sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, 20000, 'pending_confirmation', 'cash_on_delivery', NOW(), NOW())
	`, orderID2, fx.customerID, fx.shopID)
	require.NoError(t, err)

	err = orderRepo.UpdateStatusIfCurrent(
		fx.ctx,
		orderID2,
		string(entity.OrderStatusConfirmed),
		string(entity.OrderStatusPending),
		string(entity.OrderStatusPendingConfirmation),
	)
	require.NoError(t, err)

	err = sharedDB.QueryRow(`SELECT status FROM orders WHERE id = $1`, orderID2).Scan(&status)
	require.NoError(t, err)
	require.Equal(t, string(entity.OrderStatusConfirmed), status)
}

// P1-01 / C01-R2 : politique de statut de commission et exclusion des paiements escrow.
func TestV622_CommissionStatusPolicyAndEscrowExclusion(t *testing.T) {
	fx := setupV622ShopFixture(t, string(entity.OrderStatusPendingConfirmation), 10000, 10)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	now := time.Now()
	refType := "order"
	orderIDStr := fx.orderID.String()

	pA, err := entity.NewPayment(fx.shopID, fx.orderID, entity.PaymentProvider("yenga_pay"), 10000)
	require.NoError(t, err)
	require.Equal(t, entity.CommissionStatusPending, pA.CommissionStatus)
	pA.Status = entity.PaymentStatusSuccess
	pA.CompletedAt = &now
	pA.ReferenceType = &refType
	pA.ReferenceID = &orderIDStr
	pA.Version = 1
	require.NoError(t, paymentRepo.Create(fx.ctx, pA))

	orderID2 := uuid.New()
	t.Cleanup(func() {
		_, _ = sharedDB.Exec(`DELETE FROM payments WHERE order_id = $1`, orderID2)
		_, _ = sharedDB.Exec(`DELETE FROM orders WHERE id = $1`, orderID2)
	})
	_, err = sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, 'pending_confirmation', 'cash_on_delivery', NOW(), NOW())
	`, orderID2, fx.customerID, fx.shopID)
	require.NoError(t, err)

	orderID2Str := orderID2.String()
	pB, err := entity.NewPayment(fx.shopID, orderID2, entity.PaymentProvider("yenga_pay"), 10000)
	require.NoError(t, err)
	pB.Status = entity.PaymentStatusSuccess
	pB.CommissionStatus = entity.CommissionStatusEscrowRetained
	pB.CompletedAt = &now
	pB.ReferenceType = &refType
	pB.ReferenceID = &orderID2Str
	pB.Metadata = map[string]interface{}{"escrow_created": true}
	pB.Version = 1
	require.NoError(t, paymentRepo.Create(fx.ctx, pB))

	candidates, err := paymentRepo.FindCompletedWithoutCommission(fx.ctx, 200)
	require.NoError(t, err)

	foundA, foundB := false, false
	for _, c := range candidates {
		if c.ID == pA.ID {
			foundA = true
		}
		if c.ID == pB.ID {
			foundB = true
		}
	}
	require.True(t, foundA, "expected Payment A (%s) in FindCompletedWithoutCommission", pA.ID)
	require.False(t, foundB, "expected Payment B (%s) to be excluded from FindCompletedWithoutCommission", pB.ID)

	_ = paymentRepo.UpdateCommissionStatus(fx.ctx, pB.ID.String(), entity.CommissionStatusCollected, 500)

	var commStatus string
	err = sharedDB.QueryRow(`SELECT commission_status FROM payments WHERE id = $1`, pB.ID).Scan(&commStatus)
	require.NoError(t, err)
	require.Equal(t, string(entity.CommissionStatusEscrowRetained), commStatus)
}

// M102-R1, C02-R2 : OCC strict sur payments.version et sentinelle ErrEscrowNotFound.
func TestV622_StrictPaymentVersionOCCAndEscrowNotFoundSentinel(t *testing.T) {
	fx := setupV622ShopFixture(t, string(entity.OrderStatusPendingConfirmation), 10000, 10)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	refType := "order"
	orderIDStr := fx.orderID.String()
	p, err := entity.NewPayment(fx.shopID, fx.orderID, entity.PaymentProvider("yenga_pay"), 10000)
	require.NoError(t, err)
	p.Status = entity.PaymentStatusPending
	p.ReferenceType = &refType
	p.ReferenceID = &orderIDStr
	p.Version = 1
	require.NoError(t, paymentRepo.Create(fx.ctx, p))

	p.Version = 0
	err = paymentRepo.Update(fx.ctx, p)
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrPaymentConcurrentModification), "expected ErrPaymentConcurrentModification, got: %v", err)

	escrowRepo := escrowinfra.NewEscrowAccountRepositoryInfrastructure(sharedDB)
	_, err = escrowRepo.FindByOrderID(fx.ctx, uuid.New().String())
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrEscrowNotFound), "expected ErrEscrowNotFound, got: %v", err)
}

// P0-01 / C03-R2 & P2-01 : blocage escrow sur paiement en tranches et auto-release multi-tenant idempotent.
func TestV622_InstallmentPaymentEscrowHoldAndAutoReleaseMultiTenant(t *testing.T) {
	fx := setupV622ShopFixture(t, string(entity.OrderStatusDelivered), 10000, 10)

	_, err := sharedDB.Exec(`
		UPDATE orders
		SET delivered_at = NOW() - INTERVAL '40 days', installment_release_delay_days = 7
		WHERE id = $1
	`, fx.orderID)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO merchant_wallets (
			shop_id, balance_cents, held_cents, debt_cents,
			max_negative_balance_cents,
			total_sales_cents, total_commissions_cents, total_payouts_cents,
			created_at, updated_at
		) VALUES ($1, 0, 0, 0, 0, 0, 0, 0, NOW(), NOW())
	`, fx.shopID)
	require.NoError(t, err)

	for i := 1; i <= 2; i++ {
		_, err = sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
		`, uuid.New(), fx.orderID, i)
		require.NoError(t, err)
	}

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	txnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowReservationRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)
	
	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager,
		installmentRepo,
		walletRepo,
		orderRepo,
		nil,
	).WithUnitOfWork(txManager).WithEscrowReservationRepo(escrowReservationRepo)

	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager,
		orderRepo,
		walletRepo,
		nil,
	).WithTxnRepo(txnRepo).WithInstallmentRepo(installmentRepo).WithEscrowReservationRepo(escrowReservationRepo).WithUnitOfWork(txManager)

	sched := scheduler.NewInstallmentAutoReleaseScheduler(
		orderRepo,
		installmentRepo,
		disputeRepo,
		releaseUC,
		nil,
		zerolog.Nop(),
	).WithShopRepo(shopRepo)

	for tranche := 1; tranche <= 2; tranche++ {
		err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fx.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  "v622-ref-" + uuid.NewString(),
			AmountCents: 5000,
			ShopID:      fx.shopID.String(),
		})
		require.NoError(t, err)
	}

	var heldCents, balanceCents int64
	err = sharedDB.QueryRow(`SELECT held_cents, balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldCents, &balanceCents)
	require.NoError(t, err)
	require.Equal(t, int64(10000), heldCents)

	var releasedAt *time.Time
	err = sharedDB.QueryRow(`SELECT released_at FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&releasedAt)
	require.NoError(t, err)
	require.Nil(t, releasedAt)

	// Appel SANS tenant dans le contexte (valide le multi-tenant WithShopRepo)
	err = sched.RunAutoRelease(context.Background())
	require.NoError(t, err)

	err = sharedDB.QueryRow(`SELECT released_at FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&releasedAt)
	require.NoError(t, err)
	require.NotNil(t, releasedAt)

	err = sharedDB.QueryRow(`SELECT held_cents, balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldCents, &balanceCents)
	require.NoError(t, err)
	require.Equal(t, int64(0), heldCents)
	require.Greater(t, balanceCents, int64(0))
	require.LessOrEqual(t, balanceCents, int64(10000))

	// Idempotence : un second appel ne modifie ni balance_cents ni held_cents
	err = sched.RunAutoRelease(context.Background())
	require.NoError(t, err)

	var heldAfter, balanceAfter int64
	err = sharedDB.QueryRow(`SELECT held_cents, balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&heldAfter, &balanceAfter)
	require.NoError(t, err)
	require.Equal(t, int64(0), heldAfter)
	require.Equal(t, balanceCents, balanceAfter)
}

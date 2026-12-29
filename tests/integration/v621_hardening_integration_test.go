package integration

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres/installment"
	"Goshop/infrastructure/postgres/payment"
	"Goshop/infrastructure/postgres/product"
	"Goshop/infrastructure/postgres/shop"
	usersession "Goshop/infrastructure/postgres/user_session"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type v621ShopFixture struct {
	userID     uuid.UUID
	shopID     uuid.UUID
	customerID uuid.UUID
	productID  uuid.UUID
	orderID    uuid.UUID
	ctx        context.Context
}

func setupV621ShopFixture(t *testing.T) v621ShopFixture {
	t.Helper()
	require.NotNil(t, sharedDB, "sharedDB must be initialized")

	userID := uuid.New()
	shopID := uuid.New()
	customerID := uuid.New()
	productID := uuid.New()
	orderID := uuid.New()

	t.Cleanup(func() {
		_, _ = sharedDB.Exec(`DELETE FROM installment_escrow_reservations WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM payments WHERE order_id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM user_sessions WHERE user_id = $1`, userID)
		_, _ = sharedDB.Exec(`DELETE FROM orders WHERE id = $1`, orderID)
		_, _ = sharedDB.Exec(`DELETE FROM products WHERE id = $1`, productID)
		_, _ = sharedDB.Exec(`DELETE FROM customers WHERE id = $1`, customerID)
		_, _ = sharedDB.Exec(`DELETE FROM shops WHERE id = $1`, shopID)
		_, _ = sharedDB.Exec(`DELETE FROM users WHERE id = $1`, userID)
	})

	_, err := sharedDB.Exec(`
		INSERT INTO users (id, email, password, created_at, updated_at)
		VALUES ($1, $2, $3, NOW(), NOW())
	`, userID, "v621-owner-"+userID.String()[:8]+"@example.com", "hashed-password-not-used")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO shops (id, name, slug, owner_id, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, true, NOW(), NOW())
	`, shopID, "V621 Test Shop", "v621-"+shopID.String()[:8], userID)
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO customers (id, shop_id, first_name, last_name, phone, email, kyc_level, created_at, updated_at)
		VALUES ($1, $2, 'Test', 'Customer', $3, $4, 'verified', NOW(), NOW())
	`, customerID, shopID, "+22670"+shopID.String()[:6], "v621-cust-"+customerID.String()[:8]+"@example.com")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO products (id, shop_id, name, price_cents, stock, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, 10, NOW(), NOW())
	`, productID, shopID, "V621 Test Product")
	require.NoError(t, err)

	_, err = sharedDB.Exec(`
		INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at)
		VALUES ($1, $2, $3, 10000, 'pending_confirmation', 'cash_on_delivery', NOW(), NOW())
	`, orderID, customerID, shopID)
	require.NoError(t, err)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})
	return v621ShopFixture{
		userID:     userID,
		shopID:     shopID,
		customerID: customerID,
		productID:  productID,
		orderID:    orderID,
		ctx:        ctx,
	}
}

func TestV621_InstallmentEscrowReservation_FailClosedConcurrencyAndChecks(t *testing.T) {
	fx := setupV621ShopFixture(t)
	escrowRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)

	// Fail-closed: ClaimRelease without reservation in DB
	err := escrowRepo.ClaimRelease(fx.ctx, fx.orderID, fx.shopID, 10000)
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentEscrowNotFound), "expected ErrInstallmentEscrowNotFound, got: %v", err)

	var count int
	err = sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Record hold
	err = escrowRepo.RecordHold(fx.ctx, fx.orderID, fx.shopID, 10000)
	require.NoError(t, err)

	// ClaimRelease with mismatched or invalid amount must fail
	require.Error(t, escrowRepo.ClaimRelease(fx.ctx, fx.orderID, fx.shopID, 9999))
	require.Error(t, escrowRepo.ClaimRelease(fx.ctx, fx.orderID, fx.shopID, 0))
	require.Error(t, escrowRepo.ClaimRelease(fx.ctx, fx.orderID, fx.shopID, -100))

	// Concurrency: 2 goroutines racing ClaimRelease
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, notFoundCount atomic.Int64
	errs := make([]error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			e := escrowRepo.ClaimRelease(fx.ctx, fx.orderID, fx.shopID, 10000)
			errs[idx] = e
			if e == nil {
				okCount.Add(1)
			} else if errors.Is(e, repository.ErrInstallmentEscrowAlreadyReleased) {
				notFoundCount.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	require.Equal(t, int64(1), okCount.Load(), "expected exactly 1 success, errs=%v", errs)
	require.Equal(t, int64(1), notFoundCount.Load(), "expected exactly 1 ErrInstallmentEscrowAlreadyReleased, errs=%v", errs)

	var status string
	var releasedCents int64
	var releasedAt *time.Time
	err = sharedDB.QueryRow(`
		SELECT status, released_cents, released_at
		FROM installment_escrow_reservations
		WHERE order_id = $1
	`, fx.orderID).Scan(&status, &releasedCents, &releasedAt)
	require.NoError(t, err)
	require.Equal(t, "released", status)
	require.Equal(t, int64(10000), releasedCents)
	require.NotNil(t, releasedAt)

	// Migration 104 CHECK constraints enforced in PostgreSQL
	_, err = sharedDB.Exec(`
		UPDATE installment_escrow_reservations
		SET released_cents = held_cents + 1
		WHERE order_id = $1
	`, fx.orderID)
	require.Error(t, err)

	_, err = sharedDB.Exec(`
		UPDATE installment_escrow_reservations
		SET released_at = NULL
		WHERE order_id = $1
	`, fx.orderID)
	require.Error(t, err)
}

func TestV621_PaymentCommissionGuardAndVersionOCC(t *testing.T) {
	fx := setupV621ShopFixture(t)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
	refType := "order"
	refID := fx.orderID.String()
	
	p := &entity.Payment{
		ID:               uuid.New(),
		ShopID:           fx.shopID,
		OrderID:          fx.orderID,
		Status:           entity.PaymentStatusSuccess,
		AmountCents:      10000,
		Currency:         "XOF",
		Provider:         "yenga_pay",
		CommissionStatus: "pending",
		ReferenceType:    &refType,
		ReferenceID:      &refID,
		Version:          1,
	}
	require.NoError(t, paymentRepo.Create(fx.ctx, p))

	// CHECK payments.version > 0
	_, err := sharedDB.Exec(`UPDATE payments SET version = 0 WHERE id = $1`, p.ID)
	require.Error(t, err)

	// Transition pending -> collected succeeds
	require.NoError(t, paymentRepo.UpdateCommissionStatus(fx.ctx, p.ID.String(), "collected", 500))

	// Transition collected -> failed fails and preserves 'collected'
	require.Error(t, paymentRepo.UpdateCommissionStatus(fx.ctx, p.ID.String(), "failed", 500))

	var commStatus string
	err = sharedDB.QueryRow(`SELECT commission_status FROM payments WHERE id = $1`, p.ID).Scan(&commStatus)
	require.NoError(t, err)
	require.Equal(t, "collected", commStatus)

	// Non-success payment: UpdateCommissionStatus must fail without modifying row
	orderID2 := uuid.New()
	t.Cleanup(func() { _, _ = sharedDB.Exec("DELETE FROM payments WHERE order_id = $1", orderID2); _, _ = sharedDB.Exec("DELETE FROM orders WHERE id = $1", orderID2) })
	_, err = sharedDB.Exec("INSERT INTO orders (id, customer_id, shop_id, total_cents, status, payment_method, created_at, updated_at) VALUES ($1, $2, $3, 5000, 'pending_confirmation', 'cash_on_delivery', NOW(), NOW())", orderID2, fx.customerID, fx.shopID)
	require.NoError(t, err)
	refID2 := orderID2.String()
	p2 := &entity.Payment{
		ID:               uuid.New(),
		ShopID:           fx.shopID,
		OrderID:          orderID2,
		Status:           entity.PaymentStatusPending,
		AmountCents:      5000,
		Currency:         "XOF",
		Provider:         "yenga_pay",
		CommissionStatus: "pending",
		ReferenceType:    &refType,
		ReferenceID:      &refID2,
		Version:          1,
	}
	require.NoError(t, paymentRepo.Create(fx.ctx, p2))
	require.Error(t, paymentRepo.UpdateCommissionStatus(fx.ctx, p2.ID.String(), "collected", 500))

	err = sharedDB.QueryRow(`SELECT commission_status FROM payments WHERE id = $1`, p2.ID).Scan(&commStatus)
	require.NoError(t, err)
	require.Equal(t, "pending", commStatus)

	// OCC on payments.version
	loaded, err := paymentRepo.FindByID(fx.ctx, p.ID)
	require.NoError(t, err)
	copy1 := *loaded
	copy2 := *loaded

	require.NoError(t, paymentRepo.Update(fx.ctx, &copy1))

	var versionAfter int
	err = sharedDB.QueryRow(`SELECT version FROM payments WHERE id = $1`, p.ID).Scan(&versionAfter)
	require.NoError(t, err)
	require.EqualValues(t, loaded.Version+1, versionAfter)

	err = paymentRepo.Update(fx.ctx, &copy2)
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrPaymentConcurrentModification), "expected ErrPaymentConcurrentModification, got: %v", err)
}

func TestV621_ProductStockAtomicConcurrency(t *testing.T) {
	fx := setupV621ShopFixture(t)
	prodRepo := product.NewProductRepositoryInfrastructure(sharedDB)

	type atomicStockDecrementer interface {
		DecrementStockAtomic(ctx context.Context, productID string, quantity int) (int, error)
	}

	incRepo, ok := any(prodRepo).(repository.AtomicStockRestorerRepository)
	require.True(t, ok, "prodRepo must implement repository.AtomicStockRestorerRepository")

	decRepo, ok := any(prodRepo).(atomicStockDecrementer)
	require.True(t, ok, "prodRepo must implement DecrementStockAtomic(ctx, productID, quantity) (int, error)")

	// 5 concurrent decrements + 5 concurrent increments on stock = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var decOK, incOK atomic.Int64

	for i := 0; i < 5; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if _, err := decRepo.DecrementStockAtomic(fx.ctx, fx.productID.String(), 1); err == nil {
				decOK.Add(1)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if _, err := incRepo.IncrementStockAtomic(fx.ctx, fx.productID.String(), 1); err == nil {
				incOK.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	var finalStock int64
	err := sharedDB.QueryRow(`SELECT stock FROM products WHERE id = $1`, fx.productID).Scan(&finalStock)
	require.NoError(t, err)
	require.Equal(t, int64(10)-decOK.Load()+incOK.Load(), finalStock)

	// Tenant isolation: random other shop_id
	otherCtx := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	_, err = incRepo.IncrementStockAtomic(otherCtx, fx.productID.String(), 1)
	require.Error(t, err)

	var stockAfter int64
	err = sharedDB.QueryRow(`SELECT stock FROM products WHERE id = $1`, fx.productID).Scan(&stockAfter)
	require.NoError(t, err)
	require.Equal(t, finalStock, stockAfter)

	// Invalid quantities: 0 and -1
	_, err = incRepo.IncrementStockAtomic(fx.ctx, fx.productID.String(), 0)
	require.Error(t, err)
	_, err = incRepo.IncrementStockAtomic(fx.ctx, fx.productID.String(), -1)
	require.Error(t, err)

	err = sharedDB.QueryRow(`SELECT stock FROM products WHERE id = $1`, fx.productID).Scan(&stockAfter)
	require.NoError(t, err)
	require.Equal(t, finalStock, stockAfter)
}

func TestV621_UserSessionRevokeActiveAtomic(t *testing.T) {
	fx := setupV621ShopFixture(t)
	sessionRepo := usersession.NewUserSessionRepository(sharedDB)

	ctx := context.Background()
	sessionID := uuid.NewString()
	sessionTokenHash := "hash-" + uuid.NewString()

	_, err := sharedDB.Exec(`
		INSERT INTO user_sessions (
			id, user_id, session_token_hash, session_id,
			device_info, ip_address, last_activity, created_at, expires_at, is_active
		) VALUES (
			$1, $2, $3, $4,
			'{"browser":"test"}', '127.0.0.1', NOW(), NOW(), NOW() + INTERVAL '1 hour', true
		)
	`, uuid.NewString(), fx.userID, sessionTokenHash, sessionID)
	require.NoError(t, err)

	// Wrong owner
	err = sessionRepo.RevokeActiveSession(ctx, sessionID, uuid.NewString())
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrSessionNotFound), "expected ErrSessionNotFound, got: %v", err)

	var isActive bool
	err = sharedDB.QueryRow(`SELECT is_active FROM user_sessions WHERE session_id = $1`, sessionID).Scan(&isActive)
	require.NoError(t, err)
	require.True(t, isActive)

	// Concurrency: 2 goroutines revoking the same active session
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, notFoundCount atomic.Int64
	errs := make([]error, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			e := sessionRepo.RevokeActiveSession(ctx, sessionID, fx.userID.String())
			errs[idx] = e
			if e == nil {
				okCount.Add(1)
			} else if errors.Is(e, repository.ErrSessionNotFound) {
				notFoundCount.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	require.Equal(t, int64(1), okCount.Load(), "expected exactly 1 success, errs=%v", errs)
	require.Equal(t, int64(1), notFoundCount.Load(), "expected exactly 1 ErrSessionNotFound, errs=%v", errs)

	var revokedAt *time.Time
	err = sharedDB.QueryRow(`SELECT is_active, revoked_at FROM user_sessions WHERE session_id = $1`, sessionID).Scan(&isActive, &revokedAt)
	require.NoError(t, err)
	require.False(t, isActive)
	require.NotNil(t, revokedAt)

	// Expired session
	expiredSessionID := uuid.NewString()
	_, err = sharedDB.Exec(`
		INSERT INTO user_sessions (
			id, user_id, session_token_hash, session_id,
			device_info, ip_address, last_activity, created_at, expires_at, is_active
		) VALUES (
			$1, $2, $3, $4,
			'{"browser":"test-exp"}', '127.0.0.1', NOW() - INTERVAL '2 hours', NOW() - INTERVAL '2 hours', NOW() - INTERVAL '1 hour', true
		)
	`, uuid.NewString(), fx.userID, "hash-"+uuid.NewString(), expiredSessionID)
	require.NoError(t, err)

	err = sessionRepo.RevokeActiveSession(ctx, expiredSessionID, fx.userID.String())
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrSessionNotFound), "expected ErrSessionNotFound, got: %v", err)
}

func TestV621_ShopKYCTransitionAtomic(t *testing.T) {
	fx := setupV621ShopFixture(t)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)

	_, err := sharedDB.Exec(`UPDATE shops SET kyc_status = 'pending' WHERE id = $1`, fx.shopID)
	require.NoError(t, err)

	ctx := context.Background()
	adminID := uuid.New()
	reason := "missing documents"

	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, notPendingCount atomic.Int64
	errs := make([]error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		e := shopRepo.UpdateKYCStatus(ctx, fx.shopID, entity.ShopKYCStatusVerified, adminID.String(), nil)
		errs[0] = e
		if e == nil {
			okCount.Add(1)
		} else if errors.Is(e, repository.ErrShopKYCNotPending) {
			notPendingCount.Add(1)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		e := shopRepo.UpdateKYCStatus(ctx, fx.shopID, entity.ShopKYCStatusRejected, adminID.String(), &reason)
		errs[1] = e
		if e == nil {
			okCount.Add(1)
		} else if errors.Is(e, repository.ErrShopKYCNotPending) {
			notPendingCount.Add(1)
		}
	}()
	close(start)
	wg.Wait()

	require.Equal(t, int64(1), okCount.Load(), "expected exactly 1 success, errs=%v", errs)
	require.Equal(t, int64(1), notPendingCount.Load(), "expected exactly 1 ErrShopKYCNotPending, errs=%v", errs)

	var kycStatus string
	var rejectionReason *string
	err = sharedDB.QueryRow(`SELECT kyc_status, kyc_rejection_reason FROM shops WHERE id = $1`, fx.shopID).Scan(&kycStatus, &rejectionReason)
	require.NoError(t, err)

	if kycStatus == string(entity.ShopKYCStatusVerified) {
		require.Nil(t, rejectionReason)
	} else if kycStatus == string(entity.ShopKYCStatusRejected) {
		require.NotNil(t, rejectionReason)
		require.Equal(t, reason, *rejectionReason)
	} else {
		t.Fatalf("unexpected kyc_status: %s", kycStatus)
	}
}

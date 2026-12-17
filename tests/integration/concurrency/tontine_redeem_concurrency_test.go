//go:build integration

package concurrency

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"

	voucherrepo "Goshop/infrastructure/postgres/tontine"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	walletrepo "Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// execWithDeadlockRetry exécute une requête SQL et réessaie en cas de deadlock détecté par PostgreSQL.
func execWithDeadlockRetry(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...interface{}) {
	t.Helper()
	for attempt := 1; attempt <= 3; attempt++ {
		_, err := db.ExecContext(ctx, query, args...)
		if err == nil {
			return
		}
		if strings.Contains(err.Error(), "deadlock detected") {
			t.Logf("Deadlock detected during setup, retrying (attempt %d/3)...", attempt)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		require.NoError(t, err, "DB execution failed")
	}
}

func TestTontineRedeem_ConcurrentRedemption_OnlyOneSucceeds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping concurrency test in short mode")
	}

	ctx := context.Background()
	testDB := db()
	if testDB == nil {
		t.Fatal("DB is nil. Ensure init() connected to the database.")
	}

	// 1. Setup des identifiants uniques pour ce test
	userID := uuid.New().String()
	shopID := uuid.New()
	customerID := uuid.New()
	productID := uuid.New()
	groupID := uuid.New()
	participantID := uuid.New()
	voucherID := uuid.New()

	voucherCode := fmt.Sprintf("VC%s", uuid.New().String()[:8])
	redeemedBy := userID

	// Nettoyage automatique après le test (ordre inverse des dépendances)
	t.Cleanup(func() {
		_, _ = testDB.ExecContext(ctx, `DELETE FROM tontine_vouchers WHERE id = $1`, voucherID)
		_, _ = testDB.ExecContext(ctx, `DELETE FROM tontine_participants WHERE id = $1`, participantID)
		_, _ = testDB.ExecContext(ctx, `DELETE FROM tontine_groups WHERE id = $1`, groupID)
		_, _ = testDB.ExecContext(ctx, `DELETE FROM products WHERE id = $1`, productID)
		_, _ = testDB.ExecContext(ctx, `DELETE FROM customers WHERE id = $1`, customerID)
		_, _ = testDB.ExecContext(ctx, `DELETE FROM merchant_wallets WHERE shop_id = $1`, shopID.String())
		_, _ = testDB.ExecContext(ctx, `DELETE FROM shops WHERE id = $1`, shopID.String())
		_, _ = testDB.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, userID)
	})

	// A. Créer l'utilisateur
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO users (id, email, password, created_at, updated_at) 
		VALUES ($1, $2, 'hashed_password', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, userID, fmt.Sprintf("user-%s@test.com", userID[:8]))

	// B. Créer le shop (avec vérification explicite pour éviter les erreurs de FK silencieuses)
	_, err := testDB.ExecContext(ctx, `
		INSERT INTO shops (id, name, slug, owner_id, is_active, created_at, updated_at) 
		VALUES ($1, 'Test Shop', $2, $3, true, NOW(), NOW())
	`, shopID, fmt.Sprintf("shop-%s", shopID.String()[:8]), userID)
	require.NoError(t, err, "Failed to create test shop")

	// Vérifie que le shop existe bien
	var shopExists bool
	err = testDB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM shops WHERE id = $1)`, shopID).Scan(&shopExists)
	require.NoError(t, err)
	require.True(t, shopExists, "Shop must exist before creating customer")

	// C. Créer le wallet avec des fonds held
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO merchant_wallets (shop_id, balance_cents, held_cents, debt_cents) 
		VALUES ($1, 10000, 5000, 0) 
		ON CONFLICT (shop_id) DO UPDATE SET held_cents = 5000, balance_cents = 10000`, shopID.String())

	// D. Créer le customer
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO customers (id, first_name, last_name, email, shop_id, created_at, updated_at) 
		VALUES ($1, 'Test', 'Customer', $2, $3, NOW(), NOW())
	`, customerID, fmt.Sprintf("cust-%s@test.com", customerID.String()[:8]), shopID)
	require.NoError(t, err, "Failed to create test customer")

	// E. Créer le product
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO products (id, name, price_cents, stock, shop_id, created_at, updated_at) 
		VALUES ($1, 'Test Product', 10000, 10, $2, NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, productID, shopID.String())

	// F. Créer le tontine_group
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO tontine_groups (id, product_id, shop_id, creator_type, circle_type, amount_per_cycle_cents, total_cycles, invite_code, status, created_at, updated_at) 
		VALUES ($1, $2, $3, 'merchant', 'COMMERCIAL', 5000, 2, $4, 'PENDING_MEMBERS', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, groupID, productID, shopID.String(), fmt.Sprintf("INV%s", uuid.New().String()[:6]))

	// G. Créer le tontine_participant
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO tontine_participants (id, group_id, customer_id, payout_position, status, joined_at) 
		VALUES ($1, $2, $3, 1, 'active', NOW())
		ON CONFLICT (id) DO NOTHING`, participantID, groupID, customerID)

	// H. Créer le tontine_voucher avec held_amount_cents > 0
	execWithDeadlockRetry(t, ctx, testDB, `
		INSERT INTO tontine_vouchers (id, group_id, participant_id, customer_id, product_id, shop_id, voucher_code, cycle_number, status, held_amount_cents, expires_at, created_at) 
		VALUES ($1, $2, $3, $4, $5, $6, $7, 1, 'generated', 5000, NOW() + INTERVAL '1 day', NOW())
		ON CONFLICT (id) DO NOTHING`,
		voucherID, groupID, participantID, customerID, productID, shopID.String(), voucherCode)

	// 🔍 DEBUG CRITIQUE : Vérifier que les données sont bien cohérentes en base AVANT d'appeler le usecase
	var voucherShopID, walletShopID string

	err = testDB.QueryRowContext(ctx, `SELECT shop_id FROM tontine_vouchers WHERE id = $1`, voucherID).Scan(&voucherShopID)
	require.NoError(t, err, "🔍 DEBUG: Voucher must exist in DB")
	require.Equal(t, shopID.String(), voucherShopID, "🔍 DEBUG: Voucher shop_id MUST match test shopID")

	err = testDB.QueryRowContext(ctx, `SELECT shop_id FROM merchant_wallets WHERE shop_id = $1`, shopID.String()).Scan(&walletShopID)
	require.NoError(t, err, "🔍 DEBUG: Wallet MUST exist in DB before usecase call. Expected shopID: %s", shopID.String())
	require.Equal(t, shopID.String(), walletShopID, "🔍 DEBUG: Wallet shop_id MUST match test shopID")

	// 2. Initialisation des vrais composants
	txMgr := txmanager.NewTxManagerPostgresInfra(testDB)
	voucherRepo := voucherrepo.NewTontineVoucherRepositoryInfrastructure(testDB)
	walletRepo := walletrepo.NewMerchantWalletRepositoryInfrastructure(testDB)
	txnRepo := walletrepo.NewWalletTransactionRepositoryInfrastructure(testDB)

	releaseHeldUC := walletusecase.NewReleaseHeldWalletUsecase(walletRepo, txnRepo, txMgr)
	redeemUC := tontineusecase.NewRedeemTontineVoucherUsecase(voucherRepo, releaseHeldUC, txMgr)

	// Contexte avec le tenant (shop)
	shop := &entity.Shop{ID: shopID}
	ctxWithTenant := tenant.WithTenant(ctx, shop)

	// 3. Exécution concurrente
	var wg sync.WaitGroup
	results := make(chan error, 2)
	responses := make(chan *tontineusecase.RedeemTontineVoucherResponse, 2)

	req := &tontineusecase.RedeemTontineVoucherRequest{
		VoucherCode: voucherCode,
		RedeemedBy:  redeemedBy,
	}

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := redeemUC.Execute(ctxWithTenant, req)
			results <- err
			responses <- resp
		}()
	}

	wg.Wait()
	close(results)
	close(responses)

	// 4. Assertions avec diagnostic d'erreur
	successCount := 0
	var firstErr error
	var successResp *tontineusecase.RedeemTontineVoucherResponse

	for err := range results {
		if err == nil {
			successCount++
			successResp = <-responses
		} else {
			firstErr = err
			_ = <-responses // Vider le canal
		}
	}

	// 🔍 DIAGNOSTIC : Afficher l'erreur exacte si le test échoue
	if successCount != 1 {
		t.Errorf("DIAGNOSTIC: Expected 1 success, got %d. First error was: %v", successCount, firstErr)
	}

	require.Equal(t, 1, successCount, "exactly one concurrent redeem should succeed")
	require.Error(t, firstErr, "the second concurrent redeem must fail")

	require.True(t,
		containsAny(firstErr.Error(), "redeem", "release held", "not found"),
		"error should mention redeem, release held, or not found. Got: %s", firstErr.Error())

	require.NotNil(t, successResp)
	require.Equal(t, "redeemed", successResp.Status)
	require.Equal(t, int64(5000), successResp.ReleasedCents)

	// 5. Vérification en base de données
	var status string
	var heldAmount int64
	err = testDB.QueryRowContext(ctx, `
		SELECT status, held_amount_cents FROM tontine_vouchers WHERE id = $1`, voucherID).
		Scan(&status, &heldAmount)

	require.NoError(t, err)
	require.Equal(t, "redeemed", status, "voucher must be marked as redeemed in DB")
	require.Equal(t, int64(0), heldAmount, "held amount must be 0 after successful redeem")

	var finalWalletBalance, finalWalletHeld int64
	err = testDB.QueryRowContext(ctx, `
		SELECT balance_cents, held_cents FROM merchant_wallets WHERE shop_id = $1`, shopID.String()).
		Scan(&finalWalletBalance, &finalWalletHeld)

	require.NoError(t, err)
	require.Equal(t, int64(0), finalWalletHeld, "wallet held_cents must be 0")
	require.Equal(t, int64(10000), finalWalletBalance, "wallet balance must remain 10000 (held funds were already part of balance)")
}

func containsAny(s string, substrs ...string) bool {
	for _, substr := range substrs {
		if len(s) >= len(substr) {
			for i := 0; i <= len(s)-len(substr); i++ {
				if s[i:i+len(substr)] == substr {
					return true
				}
			}
		}
	}
	return false
}

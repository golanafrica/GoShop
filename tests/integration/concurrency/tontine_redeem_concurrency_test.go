//go:build integration

package concurrency

import (
	"context"
	"fmt"
	"sync"
	"testing"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"

	// ⚠️ ADAPTE CES CHEMINS si tes dossiers d'infrastructure ont des noms légèrement différents
	voucherrepo "Goshop/infrastructure/postgres/tontine"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	walletrepo "Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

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

	// ✅ FIX : voucher_code limité à 10 caractères (VARCHAR(20) max en DB)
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

	// A. Créer l'utilisateur (requis par shops.owner_id)
	_, err := testDB.ExecContext(ctx, `
		INSERT INTO users (id, email, password, created_at, updated_at) 
		VALUES ($1, $2, 'hashed_password', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, userID, fmt.Sprintf("user-%s@test.com", userID[:8]))
	require.NoError(t, err, "Failed to create test user")

	// B. Créer le shop
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO shops (id, name, slug, owner_id, is_active, created_at, updated_at) 
		VALUES ($1, 'Test Shop', $2, $3, true, NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, shopID, fmt.Sprintf("shop-%s", shopID.String()[:8]), userID)
	require.NoError(t, err, "Failed to create test shop")

	// C. Créer le wallet avec des fonds held
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO merchant_wallets (shop_id, balance_cents, held_cents, debt_cents) 
		VALUES ($1, 10000, 5000, 0) 
		ON CONFLICT (shop_id) DO UPDATE SET held_cents = 5000, balance_cents = 10000`, shopID.String())
	require.NoError(t, err, "Failed to create test wallet")

	// 🔍 DEBUG : Vérifier que le wallet a bien été créé avec les bons montants en base
	var actualHeld, actualBalance int64
	err = testDB.QueryRowContext(ctx, `SELECT held_cents, balance_cents FROM merchant_wallets WHERE shop_id = $1`, shopID.String()).Scan(&actualHeld, &actualBalance)
	require.NoError(t, err, "Failed to query wallet after creation")
	require.Equal(t, int64(5000), actualHeld, "🔍 DEBUG: Wallet held_cents should be 5000 after setup, got %d", actualHeld)
	require.Equal(t, int64(10000), actualBalance, "🔍 DEBUG: Wallet balance_cents should be 10000 after setup, got %d", actualBalance)

	// D. Créer le customer
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO customers (id, first_name, last_name, email, shop_id, created_at, updated_at) 
		VALUES ($1, 'Test', 'Customer', $2, $3, NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, customerID, fmt.Sprintf("cust-%s@test.com", customerID.String()[:8]), shopID.String())
	require.NoError(t, err, "Failed to create test customer")

	// E. Créer le product
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO products (id, name, price_cents, stock, shop_id, created_at, updated_at) 
		VALUES ($1, 'Test Product', 10000, 10, $2, NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, productID, shopID.String())
	require.NoError(t, err, "Failed to create test product")

	// F. Créer le tontine_group
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO tontine_groups (id, product_id, shop_id, creator_type, circle_type, amount_per_cycle_cents, total_cycles, invite_code, status, created_at, updated_at) 
		VALUES ($1, $2, $3, 'merchant', 'COMMERCIAL', 5000, 2, $4, 'PENDING_MEMBERS', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING`, groupID, productID, shopID.String(), fmt.Sprintf("INV%s", uuid.New().String()[:6]))
	require.NoError(t, err, "Failed to create test tontine group")

	// G. Créer le tontine_participant
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO tontine_participants (id, group_id, customer_id, payout_position, status, joined_at) 
		VALUES ($1, $2, $3, 1, 'active', NOW())
		ON CONFLICT (id) DO NOTHING`, participantID, groupID, customerID)
	require.NoError(t, err, "Failed to create test participant")

	// H. Créer le tontine_voucher avec held_amount_cents > 0
	_, err = testDB.ExecContext(ctx, `
		INSERT INTO tontine_vouchers (id, group_id, participant_id, customer_id, product_id, shop_id, voucher_code, cycle_number, status, held_amount_cents, expires_at, created_at) 
		VALUES ($1, $2, $3, $4, $5, $6, $7, 1, 'generated', 5000, NOW() + INTERVAL '1 day', NOW())
		ON CONFLICT (id) DO NOTHING`,
		voucherID, groupID, participantID, customerID, productID, shopID.String(), voucherCode)
	require.NoError(t, err, "Failed to create test voucher")

	// 🔍 DEBUG : Vérifier que le voucher a bien le held_amount_cents
	var actualVoucherHeld int64
	err = testDB.QueryRowContext(ctx, `SELECT held_amount_cents FROM tontine_vouchers WHERE id = $1`, voucherID).Scan(&actualVoucherHeld)
	require.NoError(t, err, "Failed to query voucher after creation")
	require.Equal(t, int64(5000), actualVoucherHeld, "🔍 DEBUG: Voucher held_amount_cents should be 5000 after setup, got %d", actualVoucherHeld)

	// 2. Initialisation des vrais composants (Repositories + Usecases)
	txMgr := txmanager.NewTxManagerPostgresInfra(testDB)

	// ⚠️ ADAPTE les noms des constructeurs si ils diffèrent dans ton code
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

	// 4. Assertions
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

	// PREUVE DE CONCURRENCE : Exactement 1 doit réussir
	require.Equal(t, 1, successCount, "exactly one concurrent redeem should succeed")
	require.Error(t, firstErr, "the second concurrent redeem must fail")

	// Vérifier que l'erreur est bien liée au statut du voucher (déjà redeemé ou non trouvé)
	// Note: on accepte aussi "release held" car c'est l'erreur qui remonte si le held est déjà à 0
	require.True(t,
		containsAny(firstErr.Error(), "redeem", "release held", "not found"),
		"error should mention redeem, release held, or not found. Got: %s", firstErr.Error())

	// Vérifier que la réponse réussie indique bien le release des fonds
	require.NotNil(t, successResp)
	require.Equal(t, "redeemed", successResp.Status)
	require.Equal(t, int64(5000), successResp.ReleasedCents)

	// 5. Vérification en base de données (Proof of Work)
	var status string
	var heldAmount int64
	err = testDB.QueryRowContext(ctx, `
		SELECT status, held_amount_cents FROM tontine_vouchers WHERE id = $1`, voucherID).
		Scan(&status, &heldAmount)

	require.NoError(t, err)
	require.Equal(t, "redeemed", status, "voucher must be marked as redeemed in DB")
	require.Equal(t, int64(0), heldAmount, "held amount must be 0 after successful redeem")

	// ⚠️ CORRECTION P0 : Vérifier que le wallet a bien été mis à jour (held = 0, balance = 10000)
	// Le solde ne doit PAS augmenter, car les fonds gelés en faisaient déjà partie.
	var walletBalance, walletHeld int64
	err = testDB.QueryRowContext(ctx, `
		SELECT balance_cents, held_cents FROM merchant_wallets WHERE shop_id = $1`, shopID.String()).
		Scan(&walletBalance, &walletHeld)

	require.NoError(t, err)
	require.Equal(t, int64(0), walletHeld, "wallet held_cents must be 0")
	require.Equal(t, int64(10000), walletBalance, "wallet balance must remain 10000 (held funds were already part of balance)")
}

// containsAny est un helper simple pour vérifier si une chaîne contient l'un des sous-chaînes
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

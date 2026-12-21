package integration

import (
	"context"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWalletReconciliation_MultiOperationInvariant prouve que l'invariant
// WalletBalance == LedgerNet tient après une séquence d'opérations
// (crédit partiel, full debt sweep, puis nouveau crédit).
func TestWalletReconciliation_MultiOperationInvariant(t *testing.T) {
	creditUC, _, _ := setupWalletTest(t)
	shopID := createTestShop(t)

	testCtx := tenant.WithTenant(context.Background(), &entity.Shop{
		ID: uuid.MustParse(shopID),
	})

	// 0. Initialisation : Wallet avec une dette de 30 000 centimes
	_, err := sharedDB.Exec(`
		INSERT INTO merchant_wallets (shop_id, balance_cents, debt_cents, created_at, updated_at)
		VALUES ($1, 0, 30000, NOW(), NOW())
	`, shopID)
	require.NoError(t, err)

	// 1. Crédit partiel (20 000) -> Debt sweep partiel
	_, err = creditUC.Execute(testCtx, &walletusecase.CreditWalletRequest{
		ShopID:          shopID,
		AmountCents:     20000,
		TransactionType: entity.WalletTxSaleCredit,
	})
	require.NoError(t, err)

	// 2. Full debt sweep (10 000)
	_, err = creditUC.Execute(testCtx, &walletusecase.CreditWalletRequest{
		ShopID:          shopID,
		AmountCents:     10000,
		TransactionType: entity.WalletTxSaleCredit,
	})
	require.NoError(t, err)

	// 3. Nouveau crédit qui augmente le solde (50 000)
	_, err = creditUC.Execute(testCtx, &walletusecase.CreditWalletRequest{
		ShopID:          shopID,
		AmountCents:     50000,
		TransactionType: entity.WalletTxSaleCredit,
	})
	require.NoError(t, err)

	// Vérification de l'invariant
	var walletBalance, ledgerNet int64
	err = sharedDB.QueryRow(`
		SELECT 
			COALESCE(w.balance_cents, 0),
			COALESCE(
				SUM(CASE WHEN t.amount_cents > 0 THEN COALESCE(t.gross_amount_cents, t.amount_cents) ELSE 0 END) +
				SUM(CASE WHEN t.amount_cents < 0 THEN t.amount_cents ELSE 0 END),
				0
			)
		FROM merchant_wallets w
		LEFT JOIN wallet_transactions t ON w.shop_id = t.shop_id AND t.status = 'completed'
		WHERE w.shop_id = $1
		GROUP BY w.balance_cents
	`, shopID).Scan(&walletBalance, &ledgerNet)
	require.NoError(t, err)

	assert.Equal(t, walletBalance, ledgerNet, "INVARIANT BROKEN: WalletBalance MUST equal LedgerNet after multi-operation sequence")
	assert.Equal(t, int64(50000), walletBalance, "Final balance should be exactly 50000")
}

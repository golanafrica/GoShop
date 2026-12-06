package integration

import (
	"context"
	"testing"

	"Goshop/infrastructure/withdrawal"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWithdrawalCompensationAttempt_RaceConditionWithWebhook prouve que
// RecordCompensationAttemptIfPending n'écrase pas un statut modifié par un webhook concurrent.
func TestWithdrawalCompensationAttempt_RaceConditionWithWebhook(t *testing.T) {
	require.NotNil(t, sharedDB, "Shared DB not initialized")

	ctx := context.Background()
	withdrawalRepo := withdrawal.NewWithdrawalRepositoryPostgres(sharedDB)

	// 1. Créer un shop valide (pour la FK)
	shopID := createTestShop(t)

	// 2. Créer un retrait en statut compensation_pending
	withdrawalID := uuid.New()

	_, err := sharedDB.Exec(`
		INSERT INTO withdrawals (
			id, shop_id, amount, status, payment_method, destination_number,
			compensation_attempts, created_at, updated_at
		) VALUES ($1, $2, 10000, 'compensation_pending', 'ORANGE_MONEY', '0700000000', 0, NOW(), NOW())
	`, withdrawalID, shopID)
	require.NoError(t, err)

	// 3. Simuler un webhook concurrent qui passe le retrait à 'success'
	// AVANT que le scheduler n'enregistre l'échec
	_, err = sharedDB.Exec(`
		UPDATE withdrawals
		SET status = 'success', processed_at = NOW(), updated_at = NOW()
		WHERE id = $1
	`, withdrawalID)
	require.NoError(t, err)

	// 4. Appeler la méthode conditionnelle
	updated, err := withdrawalRepo.RecordCompensationAttemptIfPending(ctx, withdrawalID, "simulated credit failure")
	require.NoError(t, err)

	// 5. La mise à jour doit avoir échoué (statut déjà changé)
	assert.False(t, updated, "La mise à jour aurait dû échouer car le statut n'est plus 'compensation_pending'")

	// 6. Vérifier en base que le statut est resté 'success'
	// et que le compteur n'a pas été incrémenté
	var status string
	var attempts int
	err = sharedDB.QueryRow(`
		SELECT status, compensation_attempts
		FROM withdrawals
		WHERE id = $1
	`, withdrawalID).Scan(&status, &attempts)
	require.NoError(t, err)

	assert.Equal(t, "success", status, "Le statut ne doit pas avoir été écrasé")
	assert.Equal(t, 0, attempts, "Le compteur de tentative ne doit pas avoir été incrémenté")
}

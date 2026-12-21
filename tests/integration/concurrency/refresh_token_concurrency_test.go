//go:build integration

package concurrency

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	authusecase "Goshop/application/usecase/auth_usecase"
	txmanager "Goshop/infrastructure/postgres/tx_manager"

	// ⚠️ VÉRIFIE CE CHEMIN : c'est l'implémentation réelle PostgreSQL de ton repository
	authrepositoryinfra "Goshop/infrastructure/postgres/auth_refresh_repository_infra"
	sessionrepositoryinfra "Goshop/infrastructure/postgres/user_session"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefreshToken_ConcurrentRotation_OnlyOneSucceeds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping concurrency test in short mode")
	}

	ctx := context.Background()
	testDB := db()
	if testDB == nil {
		t.Fatal("DB is nil. Ensure init() connected to the database.")
	}

	// Initialisation des composants avec la VRAIE base de données de test
	txManager := txmanager.NewTxManagerPostgresInfra(testDB)

	// ⚠️ ADAPTE les noms des constructeurs ci-dessous si tes dossiers sont nommés différemment
	refreshRepo := authrepositoryinfra.NewRefreshSessionPostgres(testDB)
	sessionRepo := sessionrepositoryinfra.NewUserSessionRepository(testDB)

	userID := uuid.New().String()
	oldJTI := uuid.New().String()

	// Nettoyage automatique après le test
	t.Cleanup(func() {
		_ = cleanupTestRefreshSession(ctx, oldJTI)
	})

	// 1. Insérer la session initiale en base
	err := insertTestRefreshSession(ctx, oldJTI, userID)
	require.NoError(t, err, "Failed to insert test refresh session")

	// 2. Initialiser le Usecase localement pour ce test
	uc := authusecase.NewRefreshUsecase(
		refreshRepo,
		sessionRepo,
		txManager,
		func(token string) (jwt.MapClaims, error) {
			// Simule la validation du token (en prod, c'est ta fonction de vérification JWT réelle)
			return jwt.MapClaims{
				"type": "refresh",
				"sub":  userID,
				"jti":  oldJTI,
				"role": "merchant",
			}, nil
		},
		func(sub, r string) (string, error) {
			return "mocked-access-token", nil
		},
		func(sub, jti, r string) (string, error) {
			return "mocked-refresh-token", nil
		},
		time.Now,
		func() string { return uuid.New().String() },
		24*time.Hour,
	)

	// 3. Exécution concurrente
	var wg sync.WaitGroup
	results := make(chan error, 2)

	mockToken := generateTestRefreshToken(t, userID, oldJTI)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := uc.Execute(ctx, mockToken)
			results <- err
		}()
	}

	wg.Wait()
	close(results)

	// 4. Assertions
	successCount := 0
	var firstErr error

	for err := range results {
		if err == nil {
			successCount++
		} else {
			firstErr = err
		}
	}

	// PREUVE DE CONCURRENCE : Exactement 1 doit réussir, l'autre doit échouer
	require.Equal(t, 1, successCount, "exactly one concurrent refresh should succeed")
	require.Error(t, firstErr, "the second request must fail")

	// L'erreur doit être soit "revoked" (vérification avant TX),
	// soit "unexpected server error" (si Revoke échoue car 0 ligne affectée par la concurrence)
	errMsg := firstErr.Error()
	if !strings.Contains(errMsg, "revoked") && !strings.Contains(errMsg, "unexpected server error") {
		t.Errorf("expected error to contain 'revoked' or 'unexpected server error', got: %s", errMsg)
	}

	// 5. Vérification en base (Proof of Work)
	// L'ancien token DOIT être révoqué, peu importe quelle goroutine a gagné
	revoked, err := isRefreshSessionRevoked(ctx, oldJTI)
	require.NoError(t, err)
	require.True(t, revoked, "old session must be marked as revoked in DB")
}

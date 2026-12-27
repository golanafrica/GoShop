// Package testutils fournit des utilitaires pour les tests E2E et d'intégration
package testutils

import (
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time" // 🆕 Ajouté pour le time.Sleep de sécurité

	"github.com/joho/godotenv"
	"github.com/lib/pq"

	"Goshop/config"
	"Goshop/config/setupLogging"
	"Goshop/infrastructure/postgres"
	"Goshop/internal/app"
)

// getProjectRoot retourne le chemin racine du projet
func getProjectRoot() string {
	_, filename, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(filepath.Dir(filename)))
}

// TestServer encapsule un serveur de test avec accès à la DB et à l'App
type TestServer struct {
	URL string
	DB  *sql.DB
	Srv *httptest.Server
	App *app.App // 🆕 Ajouté : pour pouvoir arrêter le scheduler Cron proprement
}

// NewTestServer démarre l'application réelle avec la base de test
func NewTestServer(t *testing.T) *TestServer {
	t.Helper()

	// 🔥 CHARGEMENT DE .env.test
	projectRoot := getProjectRoot()
	envFile := filepath.Join(projectRoot, ".env.test")

	if err := godotenv.Load(envFile); err != nil {
		t.Logf("⚠  Fichier .env.test non trouvé, utilisation des variables d'environnement")
	}

	os.Setenv("APP_ENV", "test")
	cfg := config.LoadConfig()

	db, err := postgres.Connect(cfg.GetDBConnString())
	if err != nil {
		t.Fatalf("❌ Connexion à la base de test échouée: %v", err)
	}

	// The canonical runner must have completed before an application/test
	// server starts. Replaying SQL here would duplicate non-idempotent seeds.
	if err := VerifyMigrationsFromDir(db, filepath.Join(projectRoot, "migrations")); err != nil {
		_ = db.Close()
		t.Fatalf("❌ Schéma de test incomplet: %v", err)
	}

	logger := setupLogging.NewLogger(setupLogging.Config{
		Environment: cfg.Environment,
		ServiceName: cfg.ServiceName,
		Version:     cfg.AppVersion,
		LogLevel:    "warn", // Réduit le bruit dans les logs de test
	})

	appInstance := app.NewApp(db, logger)
	server := httptest.NewServer(appInstance.Handler())

	// 🛡 CORRECTION CRITIQUE DU TIMEOUT : Nettoyage propre en fin de test
	t.Cleanup(func() {
		// 1. ARRÊTER le scheduler Cron AVANT de tronquer (sinon il garde des verrous DB)
		if appInstance.Scheduler != nil {
			appInstance.Scheduler.Stop()
		}

		// 2. Laisser un court instant (200ms) aux goroutines pour finir et libérer les connexions
		time.Sleep(200 * time.Millisecond)

		// 3. Vider les tables uniquement si le test a réussi
		if !t.Failed() {
			truncateTables(t, db)
		}

		// 4. Fermer proprement la base de données
		db.Close()
	})

	t.Logf("✅ TestServer démarré sur %s", server.URL)

	return &TestServer{
		URL: server.URL,
		DB:  db,
		Srv: server,
		App: appInstance, // 🆕 On garde une référence pour le cleanup
	}
}

// truncateTables nettoie les tables mutables entre les tests (ordre inverse des dépendances).
// On utilise DELETE plutôt que TRUNCATE ... CASCADE car les triggers BEFORE TRUNCATE
// des tables d'audit refund immutables (migrations 095-098) bloquent tout TRUNCATE
// en cascade même lorsque ces tables sont vides (SQLSTATE 23514).
func truncateTables(t *testing.T, db *sql.DB) {
	t.Helper()

	// 🛡 Astuce : Réduire le pool à 1 connexion force la fermeture des connexions "idle"
	// qui pourraient bloquer le nettoyage.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)

	// Petite pause pour laisser le pool se rétracter
	time.Sleep(100 * time.Millisecond)

	deleteStatements := []string{
		"DELETE FROM order_items",
		"DELETE FROM delivery_proofs",
		"DELETE FROM wallet_transactions",
		"DELETE FROM withdrawals",
		"DELETE FROM escrow_accounts",
		"DELETE FROM payments",
		"DELETE FROM orders",
		"DELETE FROM products",
		"DELETE FROM customers",
		"DELETE FROM merchant_wallets",
		"DELETE FROM shop_payment_settings",
		"DELETE FROM refresh_sessions",
		"DELETE FROM shops",
		"DELETE FROM users",
	}

	for _, stmt := range deleteStatements {
		if _, err := db.Exec(stmt); err != nil {
			var pqErr *pq.Error
			if errors.As(err, &pqErr) && (pqErr.Code == "23514" || pqErr.Code == "23503") {
				// Lignes protégées par un trigger d'immuabilité (23514) ou
				// référencées par une table d'audit immutable (23503) : ignoré.
				continue
			}
			t.Logf("⚠️ Échec nettoyage (%s): %v", stmt, err)
		}
	}

	// Remettre le pool à une valeur normale (au cas où la DB serait réutilisée, bien que Close() suive)
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
}

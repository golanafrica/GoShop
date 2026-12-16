package concurrency

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

var testDB *sql.DB

func init() {
	// Connexion directe pour les tests d'intégration
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		// ⚠️ ADAPTE CE DSN SI TA BASE DE TEST A UN AUTRE NOM/MOT DE PASSE
		dsn = "postgres://postgres:root@localhost:5432/goshop_test?sslmode=disable"
	}

	var err error
	testDB, err = sql.Open("postgres", dsn)
	if err != nil {
		panic("failed to open test database: " + err.Error())
	}
}

func db() *sql.DB {
	return testDB
}

func insertTestRefreshSession(ctx context.Context, jti, userID string) error {
	query := `
		INSERT INTO refresh_sessions (id, user_id, expires_at, revoked, created_at)
		VALUES ($1, $2, $3, false, NOW())
		ON CONFLICT (id) DO NOTHING
	`
	_, err := db().ExecContext(ctx, query, jti, userID, time.Now().Add(24*time.Hour))
	return err
}

func generateTestRefreshToken(t *testing.T, userID, jti string) string {
	t.Helper()
	// ✅ FIX : Utilisation de userID pour éviter l'avertissement "unused parameter"
	return "test-refresh-" + userID + "-" + jti
}

func isRefreshSessionRevoked(ctx context.Context, jti string) (bool, error) {
	var revoked bool
	err := db().QueryRowContext(ctx, `
		SELECT revoked FROM refresh_sessions WHERE id = $1
	`, jti).Scan(&revoked)
	return revoked, err
}

func cleanupTestRefreshSession(ctx context.Context, jti string) error {
	_, err := db().ExecContext(ctx, `DELETE FROM refresh_sessions WHERE id = $1`, jti)
	return err
}

// Package testutils provides migration history verification for test servers.
package testutils

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VerifyMigrationsFromDir checks the exact migration set and checksums.
// It never writes schema/data. Run the canonical migrate.sh first.
func VerifyMigrationsFromDir(db *sql.DB, migrationDir string) error {
	files, err := filepath.Glob(filepath.Join(migrationDir, "*.sql"))
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	if len(files) == 0 {
		return fmt.Errorf("no migrations found in %s", migrationDir)
	}
	manifest, err := os.ReadFile(filepath.Join(migrationDir, "manifest.txt"))
	if err != nil {
		return fmt.Errorf("read migration manifest: %w", err)
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, filepath.Base(file))
	}
	if strings.Join(names, "\n")+"\n" != string(manifest) {
		return fmt.Errorf("SQL migrations differ from release manifest")
	}
	expected := make(map[string]string, len(files))
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read migration: %w", err)
		}
		version := strings.TrimSuffix(filepath.Base(file), ".sql")
		expected[version] = fmt.Sprintf("%x", sha256.Sum256(content))
	}
	rows, err := db.Query("SELECT version, checksum_sha256 FROM public.schema_migrations")
	if err != nil {
		return fmt.Errorf("read migration history; run canonical migrate.sh: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var version string
		var checksum sql.NullString
		if err := rows.Scan(&version, &checksum); err != nil {
			return fmt.Errorf("scan migration history: %w", err)
		}
		want, ok := expected[version]
		if !ok || !checksum.Valid || checksum.String != want {
			return fmt.Errorf("unverified or unexpected migration %s; run canonical migrate.sh", version)
		}
		delete(expected, version)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read migration history: %w", err)
	}
	if len(expected) != 0 {
		return fmt.Errorf("%d migrations missing; run canonical migrate.sh", len(expected))
	}
	return nil
}

// Deprecated: migration execution is owned only by migrate.sh. This
// compatibility helper now verifies the complete schema without replay.
func RunMigrationsFromDir(db *sql.DB, migrationDir string) error {
	return VerifyMigrationsFromDir(db, migrationDir)
}

// Deprecated: verifies the entire history, never just 001_init.sql.
func RunMigrations(db *sql.DB) error {
	return VerifyMigrationsFromDir(db, filepath.Join(getProjectRoot(), "migrations"))
}

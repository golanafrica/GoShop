#!/bin/sh
set -euo pipefail

HOST="${DB_HOST:-db}"
PORT="${DB_PORT:-5432}"
USER="${DB_USER:-postgres}"
PASS="${DB_PASSWORD}"
NAME="${DB_NAME:-goshop_db}"
DIR="${MIGRATIONS_DIR:-/migrations}"
LOCK_ID="${MIGRATION_LOCK_ID:-987654321}"

if [ -z "${PASS:-}" ]; then
  echo "ERROR: DB_PASSWORD is required (no default)"
  exit 1
fi

export PGPASSWORD="$PASS"

echo "==> Waiting for Postgres at ${HOST}:${PORT}..."
i=0
until psql -h "$HOST" -p "$PORT" -U "$USER" -d "$NAME" -c "SELECT 1" >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 60 ]; then
    echo "ERROR: Postgres not ready after 60s"
    exit 1
  fi
  sleep 1
done
echo "==> Postgres is ready"

echo "==> Acquiring advisory lock and applying migrations (single connection)..."

{
  echo "SELECT pg_advisory_lock(${LOCK_ID});"
  echo "CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());"

  for f in $(ls -1 "$DIR"/*.sql 2>/dev/null | sort); do
    base=$(basename "$f")
    version=${base%.sql}
    cat <<EOF
DO \$\$
BEGIN
  IF EXISTS(SELECT 1 FROM schema_migrations WHERE version = '${version}') THEN
    RAISE NOTICE 'SKIP  ${version}';
  ELSE
    RAISE NOTICE 'APPLY ${version}';
  END IF;
END \$\$;
\\i ${f}
INSERT INTO schema_migrations (version) VALUES ('${version}') ON CONFLICT DO NOTHING;
EOF
  done

  echo "SELECT pg_advisory_unlock(${LOCK_ID});"
} | psql -h "$HOST" -p "$PORT" -U "$USER" -d "$NAME" -v ON_ERROR_STOP=1

echo "==> Migrations completed under advisory lock"
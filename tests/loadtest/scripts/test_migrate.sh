#!/bin/sh
# Integration-only harness: creates and drops a unique disposable database.
set -eu
export LC_ALL=C
if [ "${GOSHOP_MIGRATION_RUNNER_TEST:-}" != 1 ] || [ "${DB_NAME:-}" != goshop_test ]; then
  echo "ERROR: migration regression requires the explicit CI test database opt-in" >&2
  exit 1
fi
export PGPASSWORD="${DB_PASSWORD:?DB_PASSWORD required}"
HOST="${DB_HOST:-localhost}"
PORT="${DB_PORT:-5432}"
USER="${DB_USER:-postgres}"
name="goshop_migrate_regression_$$"
dir=$(mktemp -d /tmp/goshop-migrate-test.XXXXXX)
created=0
cleanup() {
  if [ "$created" = 1 ]; then
    dropdb -h "$HOST" -p "$PORT" -U "$USER" "$name"
  fi
  rm -rf "$dir"
}
trap cleanup 0
trap 'exit 1' HUP INT TERM

createdb -h "$HOST" -p "$PORT" -U "$USER" "$name"
created=1
run() {
  DB_NAME="$name" MIGRATIONS_DIR="$dir" sh tests/loadtest/scripts/migrate.sh
}
sql() { psql -X -h "$HOST" -p "$PORT" -U "$USER" -d "$name" -At -v ON_ERROR_STOP=1 -c "$1"; }
expect_failure() {
  expected=$1
  if run > "$dir/failure.log" 2>&1; then
    echo "ERROR: migration unexpectedly succeeded: $expected" >&2
    exit 1
  fi
  if ! grep -F "$expected" "$dir/failure.log"; then
    cat "$dir/failure.log" >&2
    echo "ERROR: missing expected failure: $expected" >&2
    exit 1
  fi
}

# A non-idempotent seed demonstrates that the second concurrent runner
# never executes the first migration a second time.
cat > "$dir/001_seed.sql" <<'EOF'
CREATE TABLE migration_seed (n integer NOT NULL);
INSERT INTO migration_seed VALUES (1);
EOF
printf '%s\n' 001_seed.sql > "$dir/manifest.txt"
cp "$dir/001_seed.sql" "$dir/original-seed"
run > "$dir/first.log" 2>&1 &
p1=$!
run > "$dir/second.log" 2>&1 &
p2=$!
status=0
wait "$p1" || status=1
wait "$p2" || status=1
if [ "$status" != 0 ]; then
  cat "$dir/first.log" "$dir/second.log" >&2
  exit 1
fi
test "$(sql 'SELECT count(*) FROM migration_seed')" = 1
test "$(sql 'SELECT count(*) FROM schema_migrations WHERE checksum_sha256 IS NOT NULL')" = 1

# Missing or extra SQL is detected before database mutation.
printf '%s\n' 001_seed.sql 002_missing.sql > "$dir/manifest.txt"
expect_failure "SQL migration files differ from release manifest"
printf '%s\n' 001_seed.sql > "$dir/manifest.txt"

# The explicit outer transaction envelope is normalized. Failure after
# DDL must leave neither the table nor its applied-history record.
cat > "$dir/002_upgrade.sql" <<'EOF'
-- historic wrapper
BEGIN;
CREATE TABLE upgrade_probe (n integer);
INSERT INTO upgrade_probe VALUES (5);
SELECT 1/0;
COMMIT;
EOF
printf '%s\n' 001_seed.sql 002_upgrade.sql > "$dir/manifest.txt"
expect_failure "division by zero"
test "$(sql "SELECT to_regclass('public.upgrade_probe') IS NULL")" = t
test "$(sql 'SELECT count(*) FROM schema_migrations')" = 1

# Rewrite ONLY the failed, never-applied fixture and restart.
cat > "$dir/002_upgrade.sql" <<'EOF'
BEGIN;
CREATE TABLE upgrade_probe (n integer);
INSERT INTO upgrade_probe VALUES (5);
COMMIT;
EOF
run
run
test "$(sql 'SELECT count(*) FROM upgrade_probe')" = 1
test "$(sql 'SELECT count(*) FROM migration_seed')" = 1
test "$(sql 'SELECT count(*) FROM schema_migrations')" = 2

# Existing applied bytes are immutable; no automatic checksum adoption.
printf '\n-- changed applied file\n' >> "$dir/001_seed.sql"
expect_failure "checksum mismatch for applied migration 001_seed"
cp "$dir/original-seed" "$dir/001_seed.sql"
sql "UPDATE schema_migrations SET checksum_sha256 = NULL WHERE version = '001_seed'" >/dev/null
expect_failure "legacy migration 001_seed has no verified checksum"
raw_hash=$(sha256sum "$dir/001_seed.sql")
hash=${raw_hash%% *}
sql "UPDATE schema_migrations SET checksum_sha256 = '$hash' WHERE version = '001_seed'" >/dev/null

# The legacy 056 cardinality guard blocks a subsequent migration before
# any SQL executes. Only this synthetic test DB is edited for the fixture.
cat > "$dir/056_create_platform_finance_tables.sql" <<'EOF'
CREATE TABLE platform_revenue_accounts (id integer PRIMARY KEY);
CREATE TABLE platform_guarantee_funds (id integer PRIMARY KEY);
INSERT INTO platform_revenue_accounts VALUES (1);
INSERT INTO platform_guarantee_funds VALUES (1);
EOF
printf '%s\n' 001_seed.sql 002_upgrade.sql 056_create_platform_finance_tables.sql > "$dir/manifest.txt"
run
sql "INSERT INTO platform_revenue_accounts VALUES (2)" >/dev/null
printf '%s\n' 'CREATE TABLE blocked_upgrade (n integer);' > "$dir/057_blocked_upgrade.sql"
printf '%s\n' 001_seed.sql 002_upgrade.sql 056_create_platform_finance_tables.sql 057_blocked_upgrade.sql > "$dir/manifest.txt"
expect_failure "ambiguous platform finance accounts after 056"
test "$(sql "SELECT to_regclass('public.blocked_upgrade') IS NULL")" = t
sql "DELETE FROM platform_revenue_accounts WHERE id = 2" >/dev/null
run

# Unknown and non-prefix history must not be silently ignored.
sql "INSERT INTO schema_migrations(version,checksum_sha256) VALUES ('999_unknown','unknown')" >/dev/null
expect_failure "unknown applied migration 999_unknown"
sql "DELETE FROM schema_migrations WHERE version = '999_unknown'" >/dev/null
sql "DELETE FROM schema_migrations WHERE version = '001_seed'" >/dev/null
expect_failure "migration history has a gap at 001_seed"

# A populated database with its history missing must never be re-seeded.
sql "DELETE FROM schema_migrations" >/dev/null
expect_failure "untracked existing schema"
test "$(sql 'SELECT count(*) FROM migration_seed')" = 1
test "$(sql 'SELECT count(*) FROM upgrade_probe')" = 1
echo "Migration regression: concurrency, rollback, replay, manifest and history guards passed"

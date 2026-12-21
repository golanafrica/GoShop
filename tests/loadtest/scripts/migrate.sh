#!/bin/sh
# Canonical GoShop migration runner for Compose, CI and Kubernetes.
# Never replay applied history. Each new file and its record commit together.
set -eu
export LC_ALL=C

HOST="${DB_HOST:-db}"
PORT="${DB_PORT:-5432}"
USER="${DB_USER:-postgres}"
PASS="${DB_PASSWORD:-}"
NAME="${DB_NAME:-goshop_db}"
DIR="${MIGRATIONS_DIR:-/migrations}"
LOCK_ID=987654321

if [ -z "$PASS" ]; then
  echo "ERROR: DB_PASSWORD is required (no default)" >&2
  exit 1
fi
if [ "${MIGRATION_LOCK_ID:-$LOCK_ID}" != "$LOCK_ID" ]; then
  echo "ERROR: migration advisory lock ID must be $LOCK_ID for every runner" >&2
  exit 1
fi
export PGPASSWORD="$PASS"

# Snapshot and validate the complete migration set BEFORE a DB write.
# The raw copy is hashed; only historical standalone outer BEGIN/COMMIT
# envelopes are removed from an execution copy. Never rewrite source files.
tmp=$(mktemp -d /tmp/goshop-migrate.XXXXXX)
trap 'rm -rf "$tmp"' 0
trap 'exit 1' HUP INT TERM
manifest="$tmp/manifest.sql"
actions="$tmp/actions.sql"
plan="$tmp/plan.sql"
: > "$manifest"
: > "$actions"
actual_files="$tmp/actual-files.txt"
: > "$actual_files"
if [ ! -f "$DIR/manifest.txt" ]; then
  echo "ERROR: complete release migrations/manifest.txt is required" >&2
  exit 1
fi
cp "$DIR/manifest.txt" "$tmp/expected-files.txt"
count=0

for f in "$DIR"/*.sql; do
  if [ ! -f "$f" ]; then
    echo "ERROR: no SQL migrations found in $DIR" >&2
    exit 1
  fi
  base=$(basename "$f")
  if ! printf '%s\n' "$base" | grep -Eq '^[0-9]{3}[a-z]?_[a-z0-9_]+\.sql$'; then
    echo "ERROR: unsupported migration filename: $base" >&2
    exit 1
  fi
  printf '%s\n' "$base" >> "$actual_files"
  version=${base%.sql}
  count=$((count + 1))
  raw="$tmp/$base.raw"
  normalized="$tmp/$base"
  cp "$f" "$raw"
  hash_line=$(sha256sum "$raw")
  hash=${hash_line%% *}
  if ! printf '%s\n' "$hash" | grep -Eq '^[a-f0-9]{64}$'; then
    echo "ERROR: cannot hash $base" >&2
    exit 1
  fi

  # All historic envelopes in GoShop are a single outer BEGIN; / COMMIT;
  # on standalone lines (comments and blank lines may precede/follow them).
  # Reject other standalone transaction controls or psql metacommands;
  # migration SQL is trusted source, not arbitrary SQL supplied by users.
  if ! awk '
    {
      original[NR]=$0
      s=$0
      sub(/\r$/, "", s)
      if (s ~ /^[[:space:]]*\\/) { bad=1 }
      if (s !~ /^[[:space:]]*($|--)/) {
        if (!first) first=NR
        last=NR
      }
      u=toupper(s)
      sub(/[[:space:]]*--.*$/, "", u)
      if (u ~ /^[[:space:]]*BEGIN[[:space:]]*;[[:space:]]*$/) { b++; beginLine=NR }
      else if (u ~ /^[[:space:]]*COMMIT[[:space:]]*;[[:space:]]*$/) { c++; commitLine=NR }
      else if (u ~ /^[[:space:]]*(START[[:space:]]+TRANSACTION|BEGIN[[:space:]]+(WORK|TRANSACTION)|COMMIT([[:space:]]|;)|ROLLBACK([[:space:]]|;)|PREPARE[[:space:]]+TRANSACTION|END[[:space:]]+TRANSACTION|SET[[:space:]]+TRANSACTION|SAVEPOINT[[:space:]])/) { bad=1 }
    }
    END {
      if (bad || !first || ((b || c) && (b != 1 || c != 1 || beginLine != first || commitLine != last))) exit 1
      for (i=1; i<=NR; i++) if (i != beginLine && i != commitLine) print original[i]
    }' "$raw" > "$normalized"; then
    echo "ERROR: unsupported transaction envelope or metacommand in $base" >&2
    exit 1
  fi

  printf "INSERT INTO goshop_migration_manifest VALUES ('%s','%s',%s);\n" "$version" "$hash" "$count" >> "$manifest"
  # psql evaluates the condition around BOTH the SQL and history insert.
  # Unlike the former DO/NOTICE block, a skipped file is never included.
  cat >> "$actions" <<EOF
SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE version = '$version') AS already_applied \gset
\if :already_applied
\echo SKIP $version
\else
\echo APPLY $version
BEGIN;
\i '$normalized'
INSERT INTO public.schema_migrations(version,checksum_sha256) VALUES ('$version','$hash');
COMMIT;
\endif
EOF
done

if ! cmp -s "$tmp/expected-files.txt" "$actual_files"; then
  echo "ERROR: SQL migration files differ from release manifest; refusing partial or unordered release" >&2
  exit 1
fi

# A single database connection retains the advisory lock across batches
# and releases automatically on failure/disconnect. Build the whole plan
# before invoking psql; no producer/consumer pipeline can mask errors.
cat > "$plan" <<EOF
SELECT pg_advisory_lock($LOCK_ID);
SET search_path TO public;
CREATE TEMP TABLE goshop_migration_manifest (
  version text PRIMARY KEY, checksum_sha256 text NOT NULL, position integer NOT NULL UNIQUE
);
\i '$manifest'
BEGIN;
CREATE TABLE IF NOT EXISTS public.schema_migrations (
  version text PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now(),
  checksum_sha256 text
);
ALTER TABLE public.schema_migrations ADD COLUMN IF NOT EXISTS checksum_sha256 text;
EOF

cat >> "$plan" <<'EOF'
DO $migration_guard$
DECLARE
  problem text;
  last_applied integer;
BEGIN
  -- Never infer a baseline from a populated schema with missing history.
  IF NOT EXISTS (SELECT 1 FROM public.schema_migrations)
     AND EXISTS (
       SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
       WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','S','f')
         AND c.relname <> 'schema_migrations'
     ) THEN
    RAISE EXCEPTION 'untracked existing schema; verify and adopt history explicitly before migration';
  END IF;

  SELECT h.version INTO problem FROM public.schema_migrations h
    LEFT JOIN goshop_migration_manifest m ON m.version=h.version
    WHERE m.version IS NULL ORDER BY h.version LIMIT 1;
  IF FOUND THEN
    RAISE EXCEPTION 'unknown applied migration %; restore the matching release or review history', problem;
  END IF;

  SELECT max(m.position) INTO last_applied FROM goshop_migration_manifest m
    JOIN public.schema_migrations h ON h.version=m.version;
  SELECT m.version INTO problem FROM goshop_migration_manifest m
    LEFT JOIN public.schema_migrations h ON h.version=m.version
    WHERE m.position <= last_applied AND h.version IS NULL ORDER BY m.position LIMIT 1;
  IF FOUND THEN
    RAISE EXCEPTION 'migration history has a gap at %; manual review required', problem;
  END IF;

  -- Old runners recorded filenames without checksums. An operator must
  -- first verify the applied release and schema; never invent the hashes.
  SELECT h.version INTO problem FROM public.schema_migrations h
    WHERE h.checksum_sha256 IS NULL ORDER BY h.version LIMIT 1;
  IF FOUND THEN
    RAISE EXCEPTION 'legacy migration % has no verified checksum; review history before migration', problem;
  END IF;

  SELECT h.version INTO problem FROM public.schema_migrations h
    JOIN goshop_migration_manifest m ON m.version=h.version
    WHERE h.checksum_sha256 IS DISTINCT FROM m.checksum_sha256 ORDER BY h.version LIMIT 1;
  IF FOUND THEN
    RAISE EXCEPTION 'checksum mismatch for applied migration %; do not rewrite applied SQL', problem;
  END IF;
  -- 056 had a historical non-idempotent random-ID seed. Ambiguity must
  -- be reviewed, never repaired by selecting/deleting arbitrary accounts.
  IF EXISTS (SELECT 1 FROM public.schema_migrations WHERE version='056_create_platform_finance_tables') THEN
    IF to_regclass('public.platform_revenue_accounts') IS NULL OR
       to_regclass('public.platform_guarantee_funds') IS NULL THEN
      RAISE EXCEPTION 'platform finance tables missing after migration 056';
    END IF;
    IF (SELECT count(*) FROM public.platform_revenue_accounts) <> 1 OR
       (SELECT count(*) FROM public.platform_guarantee_funds) <> 1 THEN
      RAISE EXCEPTION 'ambiguous platform finance accounts after 056; manual reconciliation required';
    END IF;
  END IF;
END
$migration_guard$;
COMMIT;
EOF
cat "$actions" >> "$plan"
cat >> "$plan" <<'EOF'
DO $migration_guard$
BEGIN
  -- 056 had a historical non-idempotent random-ID seed. Ambiguity must
  -- be reviewed, never repaired by selecting/deleting arbitrary accounts.
  IF EXISTS (SELECT 1 FROM public.schema_migrations WHERE version='056_create_platform_finance_tables') THEN
    IF to_regclass('public.platform_revenue_accounts') IS NULL OR
       to_regclass('public.platform_guarantee_funds') IS NULL THEN
      RAISE EXCEPTION 'platform finance tables missing after migration 056';
    END IF;
    IF (SELECT count(*) FROM public.platform_revenue_accounts) <> 1 OR
       (SELECT count(*) FROM public.platform_guarantee_funds) <> 1 THEN
      RAISE EXCEPTION 'ambiguous platform finance accounts after 056; manual reconciliation required';
    END IF;
  END IF;
END
$migration_guard$;
EOF
printf 'SELECT pg_advisory_unlock(%s);\n' "$LOCK_ID" >> "$plan"

echo "==> Waiting for Postgres at $HOST:$PORT..."
i=0
until psql -X -h "$HOST" -p "$PORT" -U "$USER" -d "$NAME" -c "SELECT 1" >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -ge 60 ]; then
    echo "ERROR: Postgres not ready after 60s" >&2
    exit 1
  fi
  sleep 1
done
echo "==> Applying $count ordered migrations under advisory lock"
psql -X -h "$HOST" -p "$PORT" -U "$USER" -d "$NAME" -v ON_ERROR_STOP=1 -f "$plan"
echo "==> Migration history verified; all migrations applied or safely skipped"

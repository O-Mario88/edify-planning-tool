#!/usr/bin/env bash
# Rehearses putting the new app on a copy of a country's database, on this
# machine: load the copy's file, take a snapshot of every record and total, add
# the new schemas, permissions and country registry, take it again, and compare.
#
#   platform/tools/audit/rehearse_copy.sh uganda-copy.dump uganda_copy_test out/
#
# The file is one `pg_dump --format=custom --schema=public` of a RESTORED copy,
# never of the live database. ADMIN_BASE (default postgresql://localhost:5432)
# must be this machine. The database is dropped at the end unless KEEP=1. What
# lands in out/ names no person, but its totals are the country's own.
set -euo pipefail

file="$1" name="$2" out="$3"
base="${ADMIN_BASE:-postgresql://localhost:5432}" python="${PYTHON:-python3}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
[[ "$name" =~ ^[a-z0-9_]+_test$ ]] || { echo "refused: the copy's name must end in _test" >&2; exit 2; }
[[ "$base" =~ ^postgresql://([^@/]*@)?(localhost|127\.0\.0\.1)(:[0-9]+)?$ ]] || { echo "refused: only a server on this machine" >&2; exit 2; }
# Nothing of another database or a real service may be picked up on the way.
unset DATABASE_URL EDIFY_DATABASE_URL PGHOST PGSERVICE PGDATABASE || true
url="$base/$name"
mkdir -p "$out"
since="$(date +%s)"
step() { echo "[$(($(date +%s) - since))s] $1"; }

there="$(psql "$base/postgres" -XAtc "SELECT count(*) FROM pg_database WHERE datname = '$name'")" || { echo "refused: no database server answers on this machine" >&2; exit 2; }
if [[ "$there" != 0 ]]; then
  echo "refused: $name is already there" >&2
  exit 2
fi
list="$(mktemp)"
finish() {
  rm -f "$list"
  [[ "${KEEP:-}" == 1 ]] || psql "$base/postgres" -Xqc "DROP DATABASE IF EXISTS $name"
}
trap finish EXIT

step "loading the copy"
psql "$base/postgres" -Xqc "CREATE DATABASE $name"
psql "$url" -Xqc "CREATE EXTENSION IF NOT EXISTS pg_trgm" -c "ALTER DATABASE $name SET timezone TO 'UTC'"
pg_restore --list "$file" | grep -v "SCHEMA - public" >"$list"
pg_restore --no-owner --no-privileges --exit-on-error --use-list="$list" --dbname="$url" "$file"

step "every record and total, before"
"$python" "$root/platform/tools/audit/rehearsal.py" snapshot "$url" >"$out/before.json"
"$python" "$root/platform/tools/audit/integrity.py" "$url" >"$out/contradictions.json"

step "adding the new schemas, permissions and country registry"
cd "$root/platform/backend"
export EDIFY_ENV=test EDIFY_ADMIN_DATABASE_URL="$url" EDIFY_MIGRATE_DATABASE_URL="$url"
for pass in 1 2; do # The permission files name tables the schemas make, and the other way round.
  "$root/platform/deploy/db/apply-roles.sh" >"$out/roles-$pass.log" 2>&1 || { tail -5 "$out/roles-$pass.log" >&2; exit 1; }
  [[ $pass == 1 ]] || break
  for schema in country_registry school_loans field_routes org_structure edtech program_lead teacher_learning notice_settings; do
    go run ./cmd/schemactl migrate --schema="$schema" --confirm-database="$name" >>"$out/schemas.log" 2>&1 || { tail -5 "$out/schemas.log" >&2; exit 1; }
  done
  go run ./cmd/clusterctl migrate --confirm-database="$name" >>"$out/schemas.log" 2>&1 || { tail -5 "$out/schemas.log" >&2; exit 1; }
  go run ./cmd/countryctl seed-legacy --confirm-database="$name" >"$out/registry.log" 2>&1 || { tail -5 "$out/registry.log" >&2; exit 1; }
done

step "every record and total, after"
"$python" "$root/platform/tools/audit/rehearsal.py" snapshot "$url" >"$out/after.json"
"$python" "$root/platform/tools/audit/rehearsal.py" compare "$out/before.json" "$out/after.json" | tee "$out/result.txt"
step "done"

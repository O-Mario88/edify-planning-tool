#!/bin/bash
# Starts the test copy: its own PostgreSQL (55440), the gateway (8190) and the
# web app (3100). Made-up data only; nothing else on the computer is used.
#   ./start.sh          start (the first time also builds)
#   ./start.sh stop     stop what this script started
#   ./start.sh reset    put the made-up data back as it was
set -euo pipefail
export LC_ALL="${LC_ALL:-en_US.UTF-8}" # PostgreSQL does not start on a Mac without it.
cd "$(dirname "$0")"; HERE="$PWD"; RUN="$HERE/run"; DB="$HOME/.edify-role-test/pg"
PGBIN="${PGBIN:-$(for v in 16 17 18; do for d in "$(brew --prefix 2>/dev/null)/opt/postgresql@$v/bin" "/Applications/Postgres.app/Contents/Versions/$v/bin" "/usr/lib/postgresql/$v/bin"; do [ -x "$d/initdb" ] && echo "$d" && break 2; done; done)}"
[ -n "$PGBIN" ] || { echo "PostgreSQL 16 or newer was not found. Set PGBIN to its bin folder."; exit 1; }
mkdir -p "$RUN" "$(dirname "$DB")"
A="postgresql://postgres@127.0.0.1:55440"
end() { kill "$1" 2>/dev/null || return 0; for _ in $(seq 1 25); do kill -0 "$1" 2>/dev/null || return 0; sleep 1; done; kill -9 "$1" 2>/dev/null || true; }
stop() { for p in web gateway countries; do [ -f "$RUN/$p.pid" ] && end "$(cat "$RUN/$p.pid")"; rm -f "$RUN/$p.pid"; done; [ -d "$DB" ] && "$PGBIN/pg_ctl" -D "$DB" -m fast stop >/dev/null 2>&1 || true; }
load() {
  "$PGBIN/psql" "$A/postgres" -qc "DROP DATABASE IF EXISTS edify_roles_test WITH (FORCE)" -c "CREATE DATABASE edify_roles_test"
  gunzip -c data.sql.gz | "$PGBIN/psql" "$A/edify_roles_test" -q -v ON_ERROR_STOP=1 >/dev/null
  "$PGBIN/psql" "$A/edify_roles_test" -qc "ANALYZE"
}
stop; [ "${1:-}" = stop ] && { echo "Stopped."; exit 0; }
NEW=; if [ ! -d "$DB" ]; then NEW=1; "$PGBIN/initdb" -D "$DB" -U postgres -A trust -E UTF8 --locale=C >/dev/null; fi
"$PGBIN/pg_ctl" -D "$DB" -w -l "$RUN/postgres.log" -o "-p 55440 -h 127.0.0.1 -k /tmp" start >/dev/null
if [ -n "$NEW" ]; then "$PGBIN/psql" "$A/postgres" -q -v ON_ERROR_STOP=1 -f roles.sql >/dev/null; "$PGBIN/psql" "$A/postgres" -qc "ALTER ROLE edify_gateway PASSWORD 'local-test-only'"; fi
if [ -n "$NEW" ] || [ "${1:-}" = reset ]; then load; fi
if [ "$("$PGBIN/psql" "$A/edify_roles_test" -Atc "SELECT count(*) FROM org_structure.schema_migration WHERE version = 6")" = 0 ]; then "$PGBIN/psql" "$A/edify_roles_test" -q1 -v ON_ERROR_STOP=1 -f update.sql >/dev/null; echo "Updated the database."; fi
"$PGBIN/psql" "$A/edify_roles_test" -q1 -v ON_ERROR_STOP=1 -f countries.sql >/dev/null
[ -d app ] || tar xzf app.tgz
[ -f gateway ] || { gunzip -c gateway.gz > gateway; chmod +x gateway; }
export EDIFY_ENV=test EDIFY_JWT_SECRET=local-role-test-signing-secret-0123456789abcdef EDIFY_HTTP_ADDR=127.0.0.1:8190
cd "$RUN"
# Made-up totals of Kenya and Rwanda, so the regional pages have several countries.
nohup node "$HERE/countries.mjs" > "$RUN/countries.log" 2>&1 & echo $! > "$RUN/countries.pid"
export EDIFY_DOOR_URL=http://127.0.0.1:8195 EDIFY_DOOR_KEY=ug-key-ug-key-ug-key-ug-key-ug-key-ug-key-
EDIFY_DATABASE_URL="postgresql://edify_gateway:local-test-only@127.0.0.1:55440/edify_roles_test" nohup "${GATEWAY:-$HERE/gateway}" > "$RUN/gateway.log" 2>&1 & echo $! > "$RUN/gateway.pid"
cd "$HERE"
cd app/platform/web
export EDIFY_ENV=development EDIFY_GATEWAY_URL=http://localhost:8190
[ -d node_modules ] || npm ci --no-audit --no-fund
[ -f .next/BUILD_ID ] || npm run build
nohup node_modules/.bin/next start --port 3100 > "$RUN/web.log" 2>&1 & echo $! > "$RUN/web.pid"
sleep 2
for p in web gateway countries; do kill -0 "$(cat "$RUN/$p.pid")" 2>/dev/null || { echo "The $p did not start: another program holds its port. See $RUN/$p.log."; exit 1; }; done
for _ in $(seq 1 40); do curl -sf -o /dev/null http://127.0.0.1:8190/readyz && curl -sf -o /dev/null http://localhost:3100/login && { echo "Ready: http://localhost:3100"; exit 0; }; sleep 1; done
echo "Not ready. See $RUN."; exit 1

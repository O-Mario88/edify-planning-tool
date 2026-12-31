#!/usr/bin/env bash
# Compares the app in use with the new one on the copy rehearse_copy.sh left
# (KEEP=1), on this machine: every headline figure of every role's pages, and
# System Health's counts of faulty records.
#
#   platform/tools/audit/compare_copy.sh uganda_copy_test OLD_CODE out/
#
# OLD_CODE is a checkout of the version in use. out/ holds names of figures and
# numbers, no person or school. PYTHON must have the old app's packages.
set -euo pipefail

name="$1" old="$(cd "$2" && pwd)" out="$3" port="${PORT:-8197}"
base="${ADMIN_BASE:-postgresql://localhost:5432}" python="${PYTHON:-python3}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
[[ "$name" =~ ^[a-z0-9_]+_test$ ]] || { echo "refused: the copy's name must end in _test" >&2; exit 2; }
[[ "$base" =~ ^postgresql://([^@/]*@)?(localhost|127\.0\.0\.1)(:[0-9]+)?$ ]] || { echo "refused: only a server on this machine" >&2; exit 2; }
[[ ! -e "$old/.env" ]] || { echo "refused: $old has a .env file, use a clean checkout" >&2; exit 2; }
mkdir -p "$out"
out="$(cd "$out" && pwd)"
work="$(mktemp -d)"
gateway=""
finish() {
  [[ -z "$gateway" ]] || kill "$gateway" 2>/dev/null || true
  rm -rf "$work"
}
trap finish EXIT

(cd "$root/platform/backend" && go build -o "$work/gateway" ./cmd/gateway)
secret="$("$python" -c 'import secrets; print(secrets.token_hex(32))')"
word="$("$python" -c 'import secrets; print(secrets.token_hex(16))')"
psql "$base/postgres" -Xqc "ALTER ROLE edify_gateway PASSWORD '$word'"
server="${base##*@}"
server="${server#postgresql://}"
# Only these settings: no mail, message, payment or Salesforce service.
env -i PATH="$PATH" HOME="$work" EDIFY_ENV=test EDIFY_JWT_SECRET="$secret" EDIFY_HTTP_ADDR="127.0.0.1:$port" \
  EDIFY_DATABASE_URL="postgresql://edify_gateway:$word@$server/$name" "$work/gateway" >"$work/gateway.log" 2>&1 &
gateway=$!
for _ in $(seq 60); do
  curl -sf -o /dev/null "http://127.0.0.1:$port/readyz" && break
  kill -0 "$gateway" 2>/dev/null || { tail -3 "$work/gateway.log" >&2; exit 1; }
  sleep 0.5
done
env -i PATH="$PATH" HOME="$work" EDIFY_JWT_SECRET="$secret" EDIFY_DATABASE_URL="$base/$name" \
  "$python" "$root/platform/tools/audit/numbers/compare_apps.py" "$old" "http://127.0.0.1:$port" "$out/figures.json" "${EACH:-1}" 2>"$work/old.log" ||
  { tail -5 "$work/old.log" >&2; exit 1; }

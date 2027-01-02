#!/usr/bin/env bash
# Makes the blank database that new countries' databases are copied from, or
# brings it, and every country's database here, up to the installed build.
#
#   EDIFY_ENV=staging \
#   EDIFY_HOST_DATABASE_URL=postgresql://admin@countries-db/postgres \
#   EDIFY_HOST_BLANK_DATABASE=edify_blank \
#   platform/deploy/country/make-blank.sh            # the blank one
#   platform/deploy/country/make-blank.sh --update   # it and every country's
#
# The server must hold no other system: never run it on Uganda's. Every tool
# it calls refuses production. It needs Python with requirements.txt and Go.
set -euo pipefail
root=$(cd "$(dirname "$0")/../../.." && pwd)
: "${EDIFY_ENV:?}" "${EDIFY_HOST_DATABASE_URL:?}" "${EDIFY_HOST_BLANK_DATABASE:?}"
if [ "$EDIFY_ENV" = production ]; then echo "make-blank: production is refused" >&2; exit 1; fi
if [[ "$EDIFY_HOST_DATABASE_URL" == *edifyplanning.app* ]]; then echo "make-blank: that is the production site" >&2; exit 1; fi

url_for() { python3 - "$1" <<'PY'
import os, sys, urllib.parse as u
p = u.urlsplit(os.environ["EDIFY_HOST_DATABASE_URL"])
print(u.urlunsplit(p._replace(path="/" + sys.argv[1])))
PY
}
query() { psql "$EDIFY_HOST_DATABASE_URL" -v ON_ERROR_STOP=1 -Atq -c "$1"; }

migrate() {
  local name=$1 url; url=$(url_for "$name")
  (cd "$root" && DATABASE_URL="$url" "${PYTHON:-python3}" manage.py migrate --noinput)
  EDIFY_ADMIN_DATABASE_URL="$url" "$root/platform/deploy/db/apply-roles.sh"
  for schema in country_registry cluster_leadership school_loans field_routes org_structure edtech teacher_learning program_lead notice_settings; do
    (cd "$root/platform/backend" && EDIFY_MIGRATE_DATABASE_URL="$url" go run ./cmd/schemactl migrate --schema="$schema" --confirm-database="$name")
  done
  # The setup files that grant on a schema need it to be there first.
  EDIFY_ADMIN_DATABASE_URL="$url" "$root/platform/deploy/db/apply-roles.sh"
}

[[ "$EDIFY_HOST_BLANK_DATABASE" =~ ^[a-z][a-z0-9_]{2,40}$ ]] || { echo "make-blank: the blank database's name must be small letters, digits and _" >&2; exit 1; }
if [ "$(query "SELECT count(*) FROM pg_database WHERE datname = '$EDIFY_HOST_BLANK_DATABASE'")" = 0 ]; then
  query "CREATE DATABASE $EDIFY_HOST_BLANK_DATABASE"
fi
migrate "$EDIFY_HOST_BLANK_DATABASE"
(cd "$root/platform/backend" && go run ./cmd/countryhost mark-blank)

if [ "${1:-}" = --update ]; then
  # Only databases the country setup finished and marked as its own. Restart
  # countryhost afterwards: it puts each country back in the shared
  # functions before it starts that country's copy.
  for name in $(query "SELECT datname FROM pg_database WHERE shobj_description(oid, 'pg_database') LIKE 'edify: country database: %' ORDER BY datname"); do
    migrate "$name"
  done
fi

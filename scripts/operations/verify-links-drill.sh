#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

[ "${SUBWEB_DRILL_ISOLATED:-0}" = 1 ] \
  || operations_fail 'set SUBWEB_DRILL_ISOLATED=1 to run the isolated short-link drill.'
require_docker
if docker compose ls --format '{{.Name}}' 2>/dev/null | grep -qx subweb; then
  operations_fail 'refusing to drill while a production "subweb" Compose project exists.'
fi

gateway_image=${SUBWEB_DRILL_GATEWAY_IMAGE:-subweb:drill}
gateway_image_id=$(run_docker_environment docker image inspect --format '{{.Id}}' "$gateway_image" 2>/dev/null) \
  || operations_fail 'build a local Gateway image first (docker build -t subweb:drill .) or set SUBWEB_DRILL_GATEWAY_IMAGE.'
redis_image=$(node "$operations_project_root/scripts/runtime-image-contract.mjs" env \
  | sed -n 's/^REDIS_IMAGE=//p')
[ -n "$redis_image" ] || operations_fail 'unable to read the locked Redis image.'

project_name="subweb-drill-$$"
drill_root=$(mktemp -d "${TMPDIR:-/tmp}/subweb-links-drill.XXXXXX")
export COMPOSE_PROJECT_NAME=$project_name
export COMPOSE_FILE=$drill_root/compose.yaml
export SUBWEB_ENV_FILE=$drill_root/.env
export SUBWEB_OPERATIONS_LOCK=$drill_root/operations.lock
redis_password=$(openssl rand -hex 32)

cleanup() {
  docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$drill_root"
  rm -rf "$SUBWEB_OPERATIONS_LOCK"
}
trap cleanup 0 HUP INT TERM

cat > "$COMPOSE_FILE" <<EOF
name: $project_name
services:
  redis:
    image: "$redis_image"
    command: ["redis-server", "--appendonly", "yes", "--requirepass", "$redis_password"]
    volumes: [redis-data:/data]
    healthcheck:
      test: [CMD, redis-cli, --no-auth-warning, -a, "$redis_password", ping]
      interval: 2s
      timeout: 2s
      retries: 20
  gateway:
    image: "$redis_image"
    entrypoint: ["/bin/sh", "-c", "sleep infinity"]
  linkvirel:
    image: "$redis_image"
    entrypoint: ["/bin/sh", "-c", "sleep infinity"]
volumes:
  redis-data:
    name: "$project_name-target"
EOF
chmod 600 "$COMPOSE_FILE"

cat > "$SUBWEB_ENV_FILE" <<EOF
SHORT_LINKS_ENABLED=true
SHORTLINK_REDIS_PASSWORD=$redis_password
REDIS_IMAGE=$redis_image
SUBWEB_IMAGE=$gateway_image_id
EOF
chmod 600 "$SUBWEB_ENV_FILE"

compose up -d --wait >/dev/null

redis_cli() {
  compose exec -T redis env REDISCLI_AUTH="$redis_password" redis-cli --no-auth-warning "$@"
}
redis_cli SET drillperma https://example.com/permanent >/dev/null
redis_cli SET drillfuture https://example.com/future EX 86400 >/dev/null
redis_cli SET drillexpire https://example.com/soon EX 3600 >/dev/null

mkdir -m 700 "$drill_root/backups"
"$operations_project_root/scripts/operations/backup-links.sh" \
  --output "$drill_root/backups/one snapshot.rdb" >/dev/null
[ -s "$drill_root/backups/one snapshot.rdb" ] || operations_fail 'drill backup is empty.'
[ -s "$drill_root/backups/one snapshot.rdb.sha256" ] || operations_fail 'drill backup checksum is missing.'
[ -f "$drill_root/backups/one snapshot.rdb.keys" ] || operations_fail 'drill backup key count is missing.'
if "$operations_project_root/scripts/operations/backup-links.sh" \
  --output "$drill_root/backups/one snapshot.rdb" >/dev/null 2>&1; then
  operations_fail 'drill backup overwrote an existing snapshot.'
fi

redis_cli DEL drillfuture >/dev/null
"$operations_project_root/scripts/operations/restore-links.sh" \
  --backup "$drill_root/backups/one snapshot.rdb" --confirm-stop-writes >/dev/null
[ "$(redis_cli GET drillfuture | tr -d '\r')" = 'https://example.com/future' ] \
  || operations_fail 'restore did not recover the deleted link.'
find "$drill_root/backups" -maxdepth 1 -name 'prerestore-*' -type d | grep -q . \
  || operations_fail 'restore did not keep a prerestore snapshot.'

python3 -I - "$drill_root/import.db" <<'PY'
import sqlite3
import sys
import time

connection = sqlite3.connect(sys.argv[1])
connection.execute("create table links (code text primary key, url text not null, created_at integer not null, expires_at integer not null default 0)")
now = int(time.time())
connection.executemany(
    "insert into links (code, url, created_at, expires_at) values (?, ?, ?, ?)",
    [
        ("drillnew1", "https://example.com/new", now, now + 86400),
        ("drillperm2", "https://example.com/perm", now, 0),
    ],
)
connection.commit()
PY

"$operations_project_root/scripts/operations/import-sqlite-links.sh" \
  --db "$drill_root/import.db" --confirm-stop-writes >/dev/null
[ "$(redis_cli GET drillnew1 | tr -d '\r')" = 'https://example.com/new' ] \
  || operations_fail 'import did not write the new link.'
if "$operations_project_root/scripts/operations/import-sqlite-links.sh" \
  --db "$drill_root/import.db" --confirm-stop-writes >/dev/null 2>&1; then
  operations_fail 'import did not stop on an existing short-code conflict.'
fi

"$operations_project_root/scripts/operations/export-links-for-v1.sh" \
  --output "$drill_root/export.tsv" >/dev/null
[ "$(wc -l < "$drill_root/export.tsv" | tr -d ' ')" = 5 ] \
  || operations_fail 'v1 export did not include all five active links.'
comparison=$("$operations_project_root/scripts/operations/compare-link-sources.sh" \
  --db "$drill_root/import.db" --export "$drill_root/export.tsv")
[ "$comparison" = 'identical=2 redis_only=3 sqlite_only=0 url_mismatch=0 expiry_mismatch=0' ] \
  || operations_fail 'exported links did not match the imported SQLite records.'

printf '%s\n' 'Isolated short-link drill passed.'

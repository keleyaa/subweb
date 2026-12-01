#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

backup=
confirmed=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --backup) [ "$#" -ge 2 ] || operations_fail '--backup requires a value.'; backup=$2; shift 2 ;;
    --confirm-stop-writes) confirmed=1; shift ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$backup" ] || operations_fail '--backup is required.'
[ "$confirmed" -eq 1 ] || operations_fail 'restore requires --confirm-stop-writes.'
require_absolute_regular_file "$backup" 'backup'
require_docker

enabled=$(operations_env_value SHORT_LINKS_ENABLED)
[ "$enabled" = true ] || operations_fail 'restore requires an enabled short-link profile.'
redis_image=$(operations_env_value REDIS_IMAGE)
password=$(operations_env_value SHORTLINK_REDIS_PASSWORD)

"$operations_project_root/scripts/operations/verify-links-backup.sh" --backup "$backup" >/dev/null
acquire_operations_lock

backup_directory=$(dirname -- "$backup")
backup_name=$(basename -- "$backup")
timestamp=$(date -u +%Y%m%dT%H%M%SZ)
prerestore=$backup_directory/prerestore-$timestamp
mkdir -m 700 "$prerestore" || operations_fail 'unable to create a prerestore snapshot directory.'

cd "$operations_project_root"
volume_name=$(docker volume ls --format '{{.Name}}' | grep -E '_redis-data$' | head -1 || true)
[ -n "$volume_name" ] || operations_fail 'unable to identify the redis-data volume.'

freeze_writes
compose stop redis >/dev/null || operations_fail 'unable to stop Redis.'

restore_prerestore() {
  run_docker_environment docker run --rm \
    -v "$volume_name":/data \
    -v "$prerestore":/backup:ro \
    --entrypoint /bin/sh "$redis_image" -c 'rm -rf /data/* /data/appendonlydir /data/.??* 2>/dev/null; cp -a /backup/. /data/' \
    >/dev/null 2>&1 || return 1
}

run_docker_environment docker run --rm \
  -v "$volume_name":/data:ro \
  -v "$prerestore":/backup \
  --entrypoint /bin/sh "$redis_image" -c 'cp -a /data/. /backup/' \
  || operations_fail 'unable to snapshot the current redis-data volume.'

run_docker_environment docker run --rm \
  -v "$volume_name":/data \
  -v "$backup_directory":/backup:ro \
  --entrypoint /bin/sh "$redis_image" -c "rm -rf /data/* /data/appendonlydir /data/.??* 2>/dev/null; cp /backup/$backup_name /data/dump.rdb" \
  || { restore_prerestore || operations_fail "restore install failed and the prerestore copy at $prerestore could not be applied."; operations_fail "restore install failed; prerestore copy kept at $prerestore."; }

rebuild_aof() {
  container="subweb-restore-aof-$$"
  docker rm -f "$container" >/dev/null 2>&1 || true
  # The snapshot was verified with redis-check-rdb before install. redis-cli
  # RDB streams can carry a trailer that the server rejects on reload, so the
  # loader disables only the trailer check while rebuilding the AOF.
  run_docker_environment docker run -d --name "$container" \
    -v "$volume_name":/data \
    --entrypoint redis-server "$redis_image" \
    --appendonly no --rdbchecksum no --requirepass "$password" >/dev/null \
    || operations_fail 'unable to start Redis to rebuild the AOF.'
  attempt=0
  until docker exec "$container" redis-cli --no-auth-warning -a "$password" ping 2>/dev/null | grep -q PONG; do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 30 ] || { docker rm -f "$container" >/dev/null 2>&1 || true; operations_fail 'Redis did not become ready for AOF rebuild.'; }
    sleep 1
  done
  docker exec "$container" redis-cli --no-auth-warning -a "$password" CONFIG SET appendonly yes >/dev/null \
    || { docker rm -f "$container" >/dev/null 2>&1 || true; operations_fail 'unable to enable AOF for the restored data.'; }
  attempt=0
  until docker exec "$container" redis-cli --no-auth-warning -a "$password" INFO persistence 2>/dev/null | grep -q 'aof_rewrite_in_progress:0'; do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 60 ] || { docker rm -f "$container" >/dev/null 2>&1 || true; operations_fail 'AOF rebuild did not complete.'; }
    sleep 1
  done
  docker exec "$container" redis-cli --no-auth-warning -a "$password" SHUTDOWN NOSAVE >/dev/null 2>&1 || true
  docker rm -f "$container" >/dev/null 2>&1 || true
}

rebuild_aof

if ! compose up -d --wait >/dev/null; then
  compose stop redis >/dev/null 2>&1 || true
  restore_prerestore || operations_fail "restart failed and the prerestore copy at $prerestore could not be applied."
  compose up -d --wait >/dev/null || operations_fail 'stack did not restart after rolling back the failed restore.'
  operations_fail "restore failed; prerestore copy kept at $prerestore."
fi

expected_keys=$( [ -f "$backup.keys" ] && cat "$backup.keys" || true )
actual_keys=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning DBSIZE | tr -d '\r')
if [ -n "$expected_keys" ] && [ "$actual_keys" != "$expected_keys" ]; then
  compose stop redis >/dev/null 2>&1 || true
  restore_prerestore || operations_fail "key count mismatch and the prerestore copy at $prerestore could not be applied."
  compose up -d --wait >/dev/null || operations_fail 'stack did not restart after rolling back the key-count mismatch.'
  operations_fail "restored key count $actual_keys does not match snapshot $expected_keys; prerestore copy kept at $prerestore."
fi

release_operations_lock
printf 'Short-link backup restored from %s (keys=%s, prerestore=%s).\\n' "$backup" "$actual_keys" "$prerestore"

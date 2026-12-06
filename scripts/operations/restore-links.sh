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
expected_keys=
if [ -e "$backup.keys" ] || [ -L "$backup.keys" ]; then
  require_absolute_regular_file "$backup.keys" 'snapshot key count'
  expected_keys=$(cat "$backup.keys") || operations_fail 'unable to read snapshot key count.'
  case "$expected_keys" in ''|*[!0-9]*) operations_fail 'invalid snapshot key count.' ;; esac
fi
acquire_operations_lock

cd "$operations_project_root"
redis_container=$(compose ps --all --quiet redis) || operations_fail 'unable to inspect the selected Redis service.'
case "$redis_container" in
  ''|*[!0-9a-f]*) operations_fail 'expected one Redis container in the selected Compose project.' ;;
esac
volume_name=$(run_docker_environment docker inspect --type container --format \
  '{{range .Mounts}}{{if and (eq .Destination "/data") (eq .Type "volume")}}{{println .Name}}{{end}}{{end}}' "$redis_container") \
  || operations_fail 'unable to inspect the selected Redis container mounts.'
case "$volume_name" in
  ''|*[!a-zA-Z0-9_.-]*) operations_fail 'expected one named Redis volume mounted at /data.' ;;
esac

backup_directory=$(dirname -- "$backup")
backup_name=$(basename -- "$backup")
timestamp=$(date -u +%Y%m%dT%H%M%SZ)
prerestore=$backup_directory/prerestore-$timestamp
mkdir -m 700 "$prerestore" || operations_fail 'unable to create a prerestore snapshot directory.'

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

rollback_restore() {
  reason=$1
  require_writers_stopped
  compose stop redis >/dev/null || operations_fail "$reason; unable to stop Redis for rollback. Snapshot: $prerestore."
  restore_prerestore || operations_fail "$reason; unable to restore the snapshot at $prerestore."
  compose up -d --wait >/dev/null || operations_fail "$reason; original data restored but stack did not restart. Snapshot: $prerestore."
  operations_fail "$reason; original data restored. Snapshot kept at $prerestore."
}

run_docker_environment docker run --rm \
  -v "$volume_name":/data \
  -v "$backup_directory":/backup:ro \
  --entrypoint /bin/sh "$redis_image" -c 'rm -rf /data/* /data/appendonlydir /data/.??* 2>/dev/null; cp -- "/backup/$1" /data/dump.rdb' sh "$backup_name" \
  || rollback_restore 'Restore install failed'

rebuild_aof() {
  attempt=0
  until run_docker_environment docker exec "$container" redis-cli --no-auth-warning -a "$password" ping 2>/dev/null | grep -q PONG; do
    attempt=$((attempt + 1))
    [ "$attempt" -lt 30 ] || return 1
    sleep 1
  done
  run_docker_environment docker exec "$container" redis-cli -e --no-auth-warning -a "$password" CONFIG SET appendonly yes >/dev/null \
    || return 1
  attempt=0
  while [ "$attempt" -lt 60 ]; do
    persistence=$(run_docker_environment docker exec "$container" redis-cli --no-auth-warning -a "$password" INFO persistence | tr -d '\r')
    if printf '%s\n' "$persistence" | grep -qx 'aof_rewrite_in_progress:0' &&
       printf '%s\n' "$persistence" | grep -qx 'aof_rewrite_scheduled:0' &&
       printf '%s\n' "$persistence" | grep -qx 'aof_last_bgrewrite_status:ok'; then
      # A successful SHUTDOWN can terminate docker exec before it returns.
      # Wait for Redis (PID 1) and reject a forced kill or an unclean exit.
      run_docker_environment docker stop --time 30 "$container" >/dev/null || return 1
      exit_code=$(run_docker_environment docker inspect --format '{{.State.ExitCode}}' "$container") \
        || return 1
      [ "$exit_code" = 0 ]
      return $?
    fi
    attempt=$((attempt + 1))
    sleep 1
  done
  return 1
}

# The snapshot was verified with redis-check-rdb. Disabling the RDB trailer
# check applies only to this isolated loader, never the production service.
container=$(run_docker_environment docker run -d --network none \
  -v "$volume_name":/data \
  --entrypoint redis-server "$redis_image" \
  --save '' --appendonly no --rdbchecksum no --requirepass "$password") \
  || rollback_restore 'Unable to start Redis to rebuild the AOF'
if rebuild_aof; then
  rebuilt=1
else
  rebuilt=0
fi
run_docker_environment docker rm -f "$container" >/dev/null 2>&1 \
  || operations_fail "unable to remove the AOF loader safely; do not restart Redis until it has stopped. Snapshot: $prerestore."
[ "$rebuilt" -eq 1 ] || rollback_restore 'AOF rebuild failed'

# 只启动 Redis；恢复后的数据通过核对之前，不放行任何短链写操作。
compose up -d --wait --no-deps redis >/dev/null || rollback_restore 'Redis restart failed after restoring the RDB'
actual_keys=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli -e --raw --no-auth-warning DBSIZE) \
  || rollback_restore 'Unable to read the restored key count'
actual_keys=$(printf '%s' "$actual_keys" | tr -d '\r')
case "$actual_keys" in ''|*[!0-9]*) rollback_restore 'Invalid restored key count' ;; esac
if [ -n "$expected_keys" ] && [ "$actual_keys" != "$expected_keys" ]; then
  rollback_restore "Restored key count $actual_keys does not match snapshot $expected_keys"
fi

# 一旦尝试开放写入，即使部分服务启动失败，也不能再用旧卷覆盖已确认的写入。
compose up -d --wait >/dev/null || operations_fail "Writers did not restart cleanly; restored data kept. Check service status. Snapshot: $prerestore."
release_operations_lock
printf 'Short-link backup restored from %s (keys=%s, prerestore=%s).\n' "$backup" "$actual_keys" "$prerestore"

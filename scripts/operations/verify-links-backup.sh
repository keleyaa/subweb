#!/bin/sh
set -eu

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

backup=
print_count=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --db0-count) print_count=1; shift ;;
    --backup) [ "$#" -ge 2 ] || operations_fail '--backup requires a value.'; backup=$2; shift 2 ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$backup" ] || operations_fail '--backup is required.'
require_absolute_regular_file "$backup" 'backup'
[ "$(head -c 5 "$backup" 2>/dev/null || true)" = 'REDIS' ] \
  || operations_fail 'backup is not a Redis RDB file.'
require_docker

redis_image=$(operations_env_value REDIS_IMAGE)
report=$(run_docker_environment docker run --rm --network none \
  -v "$backup":/backup/dump.rdb:ro --entrypoint redis-check-rdb \
  "$redis_image" /backup/dump.rdb) || operations_fail 'RDB integrity verification failed.'

if [ "$print_count" -eq 0 ]; then
  printf 'Short-link backup verified.\n'
elif printf '%s\n' "$report" | grep -Eq 'Selecting DB ID [1-9]'; then
  # 检查器只给出全库总数；非专用 Redis 需在隔离只读副本中单独计算 DB 0。
  run_docker_environment docker run --rm --network none -v "$backup":/backup/dump.rdb:ro \
    --entrypoint sh "$redis_image" -ec '
      redis-server --port 0 --unixsocket /tmp/redis.sock --dir /backup --dbfilename dump.rdb --save "" --appendonly no >/dev/null 2>&1 &
      pid=$!
      until [ "$(redis-cli -s /tmp/redis.sock ping 2>/dev/null)" = PONG ]; do kill -0 "$pid" || exit 1; sleep 1; done
      redis-cli -e -s /tmp/redis.sock --raw DBSIZE
    ' || operations_fail 'unable to count DB 0 in the verified snapshot.'
else
  printf '%s\n' "$report" | awk '$1 == "[info]" && $2 ~ /^[0-9]+$/ && $3 == "keys" && $4 == "read" { count=$2; found++ } END { if (found!=1) exit 1; print count }' \
    || operations_fail 'RDB did not report its key count.'
fi

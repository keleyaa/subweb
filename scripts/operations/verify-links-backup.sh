#!/bin/sh
set -eu

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

backup=
while [ "$#" -gt 0 ]; do
  case "$1" in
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
run_docker_environment docker run --rm \
  -v "$backup":/backup/dump.rdb:ro \
  --entrypoint redis-check-rdb \
  "$redis_image" /backup/dump.rdb >/dev/null \
  || operations_fail 'RDB integrity verification failed.'

printf 'Short-link backup verified.\n'

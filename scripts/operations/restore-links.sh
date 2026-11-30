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

./scripts/operations/verify-links-backup.sh --backup "$backup" >/dev/null

backup_directory=$(dirname -- "$backup")
backup_name=$(basename -- "$backup")
redis_image=$(operations_env_value REDIS_IMAGE)

cd "$operations_project_root"
compose stop gateway subconverter >/dev/null 2>&1 || true
compose stop redis >/dev/null 2>&1 || true

compose run --rm --no-deps --user 0:0 --entrypoint /bin/sh \
  -v "$backup_directory":/backup:ro \
  redis -c "cp /backup/$backup_name /data/dump.rdb && rm -rf /data/appendonlydir /data/dump.rdb.tmp" \
  || operations_fail 'unable to install the backup into the Redis volume.'

compose up -d --wait >/dev/null || operations_fail 'short-link stack did not start after restore.'
printf 'Short-link backup restored from %s.\n' "$backup"

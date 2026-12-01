#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

output=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output) [ "$#" -ge 2 ] || operations_fail '--output requires a value.'; output=$2; shift 2 ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$output" ] || operations_fail '--output is required.'
case "$output" in /*) ;; *) operations_fail 'output must be an absolute path.' ;; esac
output_directory=$(dirname -- "$output")
require_private_directory "$output_directory"
[ ! -e "$output" ] || operations_fail "output already exists: $output"
acquire_operations_lock
require_docker

password=$(operations_env_value SHORTLINK_REDIS_PASSWORD)
temporary_output=$output.tmp.$$
trap 'rm -f "$temporary_output"; release_operations_lock' 0 HUP INT TERM

cd "$operations_project_root"
compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning --rdb - > "$temporary_output" \
  || operations_fail 'Redis snapshot failed.'
[ -s "$temporary_output" ] || operations_fail 'Redis snapshot is empty.'
[ "$(head -c 5 "$temporary_output" 2>/dev/null || true)" = 'REDIS' ] \
  || operations_fail 'Redis snapshot is not an RDB file.'

./scripts/operations/verify-links-backup.sh --backup "$temporary_output" >/dev/null \
  || operations_fail 'Redis snapshot failed its integrity check.'

mv "$temporary_output" "$output" || operations_fail 'unable to publish the snapshot.'
sha256_file "$output" > "$output.sha256" || operations_fail 'unable to write the snapshot checksum.'
chmod 600 "$output.sha256"
key_count=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning DBSIZE) \
  || operations_fail 'unable to read the short-link key count.'
printf '%s' "$key_count" > "$output.keys" || operations_fail 'unable to write the snapshot key count.'
chmod 600 "$output.keys"
./scripts/operations/verify-links-backup.sh --backup "$output" >/dev/null \
  || operations_fail 'published snapshot failed verification.'
trap - 0 HUP INT TERM
release_operations_lock
printf 'Short-link backup written to %s (keys=%s).\n' "$output" "$key_count"

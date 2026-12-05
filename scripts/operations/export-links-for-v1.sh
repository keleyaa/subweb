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
require_docker

password=$(operations_env_value SHORTLINK_REDIS_PASSWORD)
temporary_output=$output.tmp.$$
trap 'rm -f "$temporary_output" "$temporary_output.keys"' 0 HUP INT TERM

cd "$operations_project_root"
compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning --scan \
  | grep -Ev '^myurl:' > "$temporary_output.keys" \
  || operations_fail 'unable to enumerate short-link keys.'

: > "$temporary_output"
# Compose exec can consume stdin even with -T. Keep the key list on a separate fd.
while IFS= read -r code <&3; do
  [ -n "$code" ] || continue
  case "$code" in
    *[!A-Za-z0-9_-]*) operations_fail "invalid short code in Redis: $code" ;;
  esac
  type=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning TYPE "$code" | tr -d '\r')
  [ "$type" = string ] || operations_fail "non-string short-link value: $code"
  url=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning GET "$code" | tr -d '\r')
  [ -n "$url" ] || operations_fail "empty short-link target: $code"
  if printf '%s' "$url" | grep -q '[[:cntrl:]]'; then
    operations_fail "unsafe short-link target: $code"
  fi
  expiry=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning PEXPIRETIME "$code" | tr -d '\r')
  case "$expiry" in
    -1) expires=0 ;;
    -2) operations_fail "short code expired during export: $code" ;;
    *[!0-9]*|'') operations_fail "invalid expiry for $code" ;;
    *) expires=$((expiry / 1000)) ;;
  esac
  printf '%s\t%s\t%s\n' "$code" "$url" "$expires" >> "$temporary_output"
done 3< "$temporary_output.keys" </dev/null

rm -f "$temporary_output.keys"
[ -s "$temporary_output" ] || operations_fail 'no short links were exported.'
mv "$temporary_output" "$output" || operations_fail 'unable to publish the export.'
sha256_file "$output" > "$output.sha256" || operations_fail 'unable to write the export checksum.'
chmod 600 "$output" "$output.sha256"
trap - 0 HUP INT TERM
printf 'Exported %s short links to %s.\\n' "$(wc -l < "$output" | tr -d ' ')" "$output"

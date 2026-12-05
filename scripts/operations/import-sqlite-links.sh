#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

database=
confirmed=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --db) [ "$#" -ge 2 ] || operations_fail '--db requires a value.'; database=$2; shift 2 ;;
    --confirm-stop-writes) confirmed=1; shift ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$database" ] || operations_fail '--db is required.'
[ "$confirmed" -eq 1 ] || operations_fail 'import requires --confirm-stop-writes.'
require_absolute_regular_file "$database" 'database'
command -v python3 >/dev/null 2>&1 || operations_fail 'python3 is required.'
require_docker

enabled=$(operations_env_value SHORT_LINKS_ENABLED)
[ "$enabled" = true ] || operations_fail 'import requires an enabled short-link profile.'
gateway_image=$(operations_env_value SUBWEB_IMAGE)
password=$(operations_env_value SHORTLINK_REDIS_PASSWORD)

work_directory=$(mktemp -d "${TMPDIR:-/tmp}/subweb-link-import.XXXXXX")
trap 'rm -rf "$work_directory"' 0 HUP INT TERM
database_directory=$(dirname -- "$database")
database_name=$(basename -- "$database")

cd "$operations_project_root"
run_docker_environment docker run --rm \
  -v "$database_directory":/backup:ro \
  --entrypoint /app/gateway \
  "$gateway_image" \
  --export-links -db "/backup/$database_name" > "$work_directory/links.resp" 2> "$work_directory/export.log" \
  || operations_fail 'SQLite export failed.'

python3 - "$work_directory/links.resp" > "$work_directory/links.tsv" <<'PY'
import sys

path = sys.argv[1]
with open(path, "rb") as handle:
    data = handle.read()
position = 0
records = []
while position < len(data):
    if data[position:position + 1] != b"*":
        raise SystemExit("export is not RESP")
    end = data.index(b"\r\n", position)
    count = int(data[position + 1:end])
    position = end + 2
    parts = []
    for _ in range(count):
        if data[position:position + 1] != b"$":
            raise SystemExit("export length is invalid")
        end = data.index(b"\r\n", position)
        length = int(data[position + 1:end])
        start = end + 2
        parts.append(data[start:start + length])
        position = start + length + 2
    if len(parts) != count or parts[0] != b"SET":
        raise SystemExit("export command is invalid")
    code, url = parts[1], parts[2]
    expires = "0"
    if len(parts) == 6 and parts[3] == b"NX" and parts[4] == b"PXAT":
        expires = parts[5].decode()
    sys.stdout.write(f"{code.decode()}\t{url.decode()}\t{expires}\n")
    records.append(code)
if not records:
    sys.stderr.write("export contained no importable links\n")
PY
[ -s "$work_directory/links.tsv" ] || operations_fail 'SQLite export produced no importable links.'

freeze_writes

conflicts=0
# Compose exec can consume stdin even with -T. Keep records on a separate fd.
while IFS="$(printf '\t')" read -r code _rest <&3; do
  code_exists=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli -e --no-auth-warning --raw EXISTS "$code") \
    || { thaw_writes; operations_fail 'unable to check for existing short codes.'; }
  case "$code_exists" in
    1) conflicts=$((conflicts + 1)) ;;
    0) ;;
    *) thaw_writes; operations_fail 'unexpected response while checking for existing short codes.' ;;
  esac
done 3< "$work_directory/links.tsv" </dev/null
[ "$conflicts" -eq 0 ] || { thaw_writes; operations_fail "$conflicts short-code conflicts already exist in Redis; nothing was written."; }

cat "$work_directory/links.resp" | compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --pipe >/dev/null \
  || { thaw_writes; operations_fail 'Redis import pipe failed.'; }

mismatches=0
while IFS="$(printf '\t')" read -r code url expires <&3; do
  actual_url=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning GET "$code" | tr -d '\r') || mismatches=$((mismatches + 1))
  [ "$actual_url" = "$url" ] || mismatches=$((mismatches + 1))
  if [ "$expires" != 0 ]; then
    actual_expiry=$(compose exec -T redis env REDISCLI_AUTH="$password" redis-cli --no-auth-warning PEXPIRETIME "$code" | tr -d '\r') || mismatches=$((mismatches + 1))
    [ "$actual_expiry" = "$expires" ] || mismatches=$((mismatches + 1))
  fi
done 3< "$work_directory/links.tsv" </dev/null
[ "$mismatches" -eq 0 ] || { thaw_writes; operations_fail "$mismatches imported records failed verification."; }

thaw_writes
printf 'Imported %s short links from %s.\\n' "$(wc -l < "$work_directory/links.tsv" | tr -d ' ')" "$database"

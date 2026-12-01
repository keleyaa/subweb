#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

database=
export_file=
while [ "$#" -gt 0 ]; do
  case "$1" in
    --db) [ "$#" -ge 2 ] || operations_fail '--db requires a value.'; database=$2; shift 2 ;;
    --export) [ "$#" -ge 2 ] || operations_fail '--export requires a value.'; export_file=$2; shift 2 ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$database" ] || operations_fail '--db is required.'
[ -n "$export_file" ] || operations_fail '--export is required.'
require_absolute_regular_file "$database" 'database'
require_absolute_regular_file "$export_file" 'export'
command -v python3 >/dev/null 2>&1 || operations_fail 'python3 is required.'

python3 - "$database" "$export_file" <<'PY'
import sqlite3
import sys

database, export_path = sys.argv[1], sys.argv[2]
sqlite_rows = {}
connection = sqlite3.connect(f"file:{database}?mode=ro", uri=True)
for code, url, expires in connection.execute("select code, url, expires_at from links"):
    sqlite_rows[code] = (url, expires)

redis_rows = {}
with open(export_path, encoding="utf-8") as handle:
    for line in handle:
        code, url, expires = line.rstrip("\n").split("\t")
        redis_rows[code] = (url, int(expires))

identical = redis_only = sqlite_only = url_mismatch = expiry_mismatch = 0
for code, (url, expires) in sqlite_rows.items():
    if code not in redis_rows:
        sqlite_only += 1
        continue
    redis_url, redis_expires = redis_rows[code]
    if url != redis_url:
        url_mismatch += 1
    elif expires != redis_expires:
        expiry_mismatch += 1
    else:
        identical += 1
redis_only = sum(1 for code in redis_rows if code not in sqlite_rows)

print(f"identical={identical} redis_only={redis_only} sqlite_only={sqlite_only} "
      f"url_mismatch={url_mismatch} expiry_mismatch={expiry_mismatch}")
PY

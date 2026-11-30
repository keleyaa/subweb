#!/bin/sh
set -eu
umask 077

# shellcheck source=lib.sh
. "$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)/lib.sh"

rdb=
confirmed=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --rdb) [ "$#" -ge 2 ] || operations_fail '--rdb requires a value.'; rdb=$2; shift 2 ;;
    --confirm-stop-writes) confirmed=1; shift ;;
    *) operations_fail "unknown argument: $1" ;;
  esac
done

[ -n "$rdb" ] || operations_fail '--rdb is required.'
[ "$confirmed" -eq 1 ] || operations_fail 'migration requires --confirm-stop-writes.'
require_absolute_regular_file "$rdb" 'rdb'

printf '%s\n' 'Validating the legacy Redis snapshot before replacing the short-link volume.'
./scripts/operations/verify-links-backup.sh --backup "$rdb" >/dev/null

exec ./scripts/operations/restore-links.sh --backup "$rdb" --confirm-stop-writes

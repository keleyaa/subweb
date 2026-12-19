#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-timing.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT

sample() {
  printf '    resource_test.go:1: r%s_timing_ns=%s limit_ns=%s\n' "$1" "$2" "$3"
}

check() {
  awk -f resource-timing.awk "$work/one" "$work/two" "$work/three"
}

require_failure() {
  local message=$1
  if check > "$work/result"; then
    printf 'resource timing unexpectedly accepted %s\n' "$message" >&2
    exit 1
  fi
  grep -Fq "$message" "$work/result"
}

for round in 50 51 52 53 54 55; do
  sample "$round" 10 100 > "$work/one"
  sample "$round" 900 100 > "$work/two"
  sample "$round" 20 100 > "$work/three"
  result=$(check)
  test "$result" = "median case=1 r${round}_timing_ns=20 limit_ns=100"
done

sample 55 100 100 > "$work/three"
require_failure 'resource timing median exceeded the limit'
sample 55 20 101 > "$work/three"
require_failure 'invalid resource timing sample'
sample 54 20 100 > "$work/three"
require_failure 'invalid resource timing sample'
printf 'PASS\n' > "$work/three"
require_failure 'resource timing requires three complete matching runs'
printf 'Resource timing self-test passed\n'

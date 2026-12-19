#!/usr/bin/env bash
# Run BOM regressions through real conversion entry points in Linux cgroups.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r54.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
  aarch64|arm64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo "unsupported Docker architecture $arch" >&2; exit 1 ;;
esac
docker image inspect "$image" >/dev/null
for pkg in engine engine/yamlcheck; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c "./internal/$pkg" -o "$work/${pkg//\//-}.test"
done
chmod 755 "$work"/*.test
run_check() {
  local pkg=$1 selector=$2
  printf '\nR54 package=%s ceiling=104857600 selector=%s\n' "$pkg" "$selector"
  docker run --rm --pull never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --memory 1g --memory-swap 1g --cpus 1 --pids-limit 256 \
    --user 65532:65532 --no-healthcheck -e GOMAXPROCS=4 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=64m,mode=1777 \
    --mount "type=bind,src=$work/${pkg//\//-}.test,dst=/check.test,readonly" \
    --mount "type=bind,src=$PWD/scripts/testdata/resource-timing.awk,dst=/timing.awk,readonly" \
    --entrypoint /bin/sh "$image" -ec '
      cd /sys/fs/cgroup
      test "$(id -u)" = 65532
      test "$(cat memory.max)" = 1073741824
      test "$(cat memory.swap.max)" = 0
      test "$(cat cpu.max)" = "100000 100000"
      test "$(cat pids.max)" = 256
      result=0
      /check.test -test.v -test.run "$1" -test.count=1 -test.timeout=60s > /tmp/test.log 2>&1 || result=$?
      cat /tmp/test.log
      if test "$result" = 0 && grep -q "r54_timing_ns=" /tmp/test.log; then
        for run in 2 3; do
          /check.test -test.v -test.run "$1" -test.count=1 -test.timeout=60s > "/tmp/test-$run.log" 2>&1 || result=$?
          cat "/tmp/test-$run.log"
          test "$result" = 0 || break
        done
        if test "$result" = 0; then
          awk -f /timing.awk /tmp/test.log /tmp/test-2.log /tmp/test-3.log || result=$?
        fi
      fi
      peak=$(cat memory.peak)
      echo "memory.peak=$peak"
      cat memory.events
      test "$result" = 0
      grep -q "^--- PASS:" /tmp/test.log
      grep -qx "oom 0" memory.events
      grep -qx "oom_kill 0" memory.events
      test "$peak" -lt 104857600
    ' r54-resource-test "$selector"
}
for mode in subscription-block subscription-comment ruleset-comment; do
  run_check engine "^TestR54BOMConversion$/^$mode$"
done
run_check engine/yamlcheck '^TestR54'
printf '\nR54 resource acceptance passed\n'

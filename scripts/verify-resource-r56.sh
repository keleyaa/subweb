#!/usr/bin/env bash
# Verify R56 subscription decoding and retain R55 regressions in Linux cgroups.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r56.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
  aarch64|arm64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo "unsupported Docker architecture $arch" >&2; exit 1 ;;
esac
docker image inspect "$image" >/dev/null
for pkg in engine engine/parser engine/yamlcheck engine/ruleset; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c "./internal/$pkg" -o "$work/${pkg//\//-}.test"
done
chmod 755 "$work"/*.test

run_check() {
  local pkg=$1 selector=$2 runs=${3:-1}
  printf '\nR56 package=%s ceiling=104857600 selector=%s\n' "$pkg" "$selector"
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
      run=1
      while test "$run" -le "$2"; do
        log="/tmp/test-$run.log"
        result=0
        /check.test -test.v -test.run "$1" -test.count=1 -test.timeout=60s > "$log" 2>&1 || result=$?
        cat "$log"
        test "$result" = 0
        grep -q "^--- PASS:" "$log"
        run=$((run + 1))
      done
      if test "$2" = 3; then
        awk -f /timing.awk /tmp/test-1.log /tmp/test-2.log /tmp/test-3.log
      fi
      peak=$(cat memory.peak)
      echo "memory.peak=$peak"
      cat memory.events
      grep -qx "oom 0" memory.events
      grep -qx "oom_kill 0" memory.events
      test "$peak" -lt 104857600
    ' r56-resource-test "$selector" "$runs"
}

for size in 130k 4MiB; do
  run_check engine "^TestR56BOMPrefixConversion$/^$size$"
done
run_check engine/parser '^TestR56BOMPrefixedSubscription$'
run_check engine/parser '^TestR56(YAMLStreamNormalization|StreamBOMCompatibility)$'

for mode in ruleset subscription; do
  run_check engine "^TestR55StreamBOMConversion$/^$mode$"
done
run_check engine/ruleset '^TestR55RulesetBOM(Budget|Compatibility)$' 3
run_check engine/yamlcheck '^TestR55(StreamBOMBudget|StreamBOMResources|LegalBOMPrecheck)$' 3
run_check engine/yamlcheck '^TestR54(LineBOMPrecheck|LegalBOMPrecheck|StructureClassification)$' 3
printf '\nR56 resource acceptance passed\n'

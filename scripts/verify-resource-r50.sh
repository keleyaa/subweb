#!/usr/bin/env bash
# Cross-compile tests, then run synthetic fixtures in isolated 1 GiB containers.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r50.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in aarch64|arm64) arch=arm64;; x86_64|amd64) arch=amd64;; *) echo "unsupported Docker architecture $arch" >&2; exit 1;; esac
bash scripts/testdata/test-resource-timing.sh
docker image inspect "$image" >/dev/null
for pkg in engine engine/parser engine/ruleset engine/yamlcheck engine/pipeline engine/renderer netguard ratelimit httpapi app ctl store; do
 name=${pkg//\//-}
 CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c "./internal/$pkg" -o "$work/$name.test"
done
chmod 755 "$work"/*.test
run_check() {
 local stage=$1 pkg=$2 pattern=$3 ceiling=$4 runs=${5:-1}
 local name=${pkg//\//-}
 printf '\nR50 stage=%s package=%s ceiling=%s selector=%s\n' "$stage" "$pkg" "$ceiling" "$pattern"
 docker run --rm --pull never --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --memory 1g --memory-swap 1g --cpus 1 \
  --pids-limit 256 --user 65532:65532 --no-healthcheck -e GOMAXPROCS=4 \
  --tmpfs /tmp:rw,nosuid,nodev,noexec,size=64m,mode=1777 \
  --mount "type=bind,src=$work/$name.test,dst=/check.test,readonly" \
  --mount "type=bind,src=$PWD/scripts/testdata/resource-timing.awk,dst=/timing.awk,readonly" \
  --entrypoint /bin/sh "$image" -ec '
   cd /sys/fs/cgroup
   test "$(cat memory.max)" = 1073741824
   test "$(cat memory.swap.max)" = 0
   test "$(cat cpu.max)" = "100000 100000"
   test "$(cat pids.max)" = 256
   run=1
   while test "$run" -le "$3"; do
    log="/tmp/test-$run.log"
    result=0
    /check.test -test.v -test.run "$1" -test.count=1 -test.timeout 180s > "$log" 2>&1 || result=$?
    cat "$log"
    test "$result" = 0
    if grep -Fq "no tests to run" "$log"; then
     echo "resource selector did not execute a test" >&2
     exit 1
    fi
    run=$((run + 1))
   done
   if test "$3" = 3; then
    awk -f /timing.awk /tmp/test-1.log /tmp/test-2.log /tmp/test-3.log
   fi
   peak=$(cat memory.peak)
   echo "memory.peak=$peak"
   cat memory.events
   grep -qx "oom 0" memory.events
   grep -qx "oom_kill 0" memory.events
   test "$peak" -lt "$2"
  ' sh "$pattern" "$ceiling" "$runs"
}
run_history() {
 local pkg=$1 names test_name part
 names=$(go test "./internal/$pkg" -list '^TestR4[789]' | sed -n '/^TestR4[789]/p')
 test -n "$names"
 while IFS= read -r test_name; do
  case "$test_name" in
   TestR48JSONLarge)
    for part in single four scalars base64 valid; do
     run_check 1 "$pkg" "^${test_name}$/^${part}$" 314572800
    done;;
   TestR48YAMLLarge)
    for part in single four base64 block valid; do
     run_check 1 "$pkg" "^${test_name}$/^${part}$" 314572800
    done;;
   *) run_check 1 "$pkg" "^${test_name}$" 314572800;;
  esac
 done <<< "$names"
}
# Retain the PRD implementation order in the acceptance run.
run_check 1 engine/parser '^TestR50(YAML|MaximumLegitimateSubscription)' 314572800 3
run_check 1 engine/ruleset '^TestR50' 314572800 3
run_check 1 engine '^TestR50' 314572800 3
run_check 1 engine/yamlcheck '^TestR50' 314572800
run_history engine/parser
run_history engine/ruleset
run_history engine
run_check 2 engine/parser '^TestR50Node' 268435456
run_check 2 engine/pipeline '^TestR50' 268435456
run_check 2 engine/renderer '^TestR50YAML' 268435456
run_check 2 engine/renderer '^TestR50LargeYAML' 268435456
run_check 2 engine/renderer '^TestR50Maximum' 314572800
run_check 3 netguard '^TestR50' 314572800
run_check 3 ratelimit '^TestR50' 314572800
run_check 3 httpapi '^TestR50' 314572800
run_check 4 app '^TestR50' 314572800
run_check 4 ctl '^TestR50' 314572800
run_check 4 store '^TestR50' 314572800
run_check 4 store '^TestOpenLargeDatabaseIsCheap$' 314572800 3
printf '\nR50 resource acceptance passed all four stages\n'

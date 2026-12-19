#!/usr/bin/env bash
# Cross-compile tests, then run synthetic fixtures in isolated 1 GiB containers.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r51.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in aarch64|arm64) arch=arm64;; x86_64|amd64) arch=amd64;; *) echo "unsupported Docker architecture $arch" >&2; exit 1;; esac
bash scripts/testdata/test-resource-timing.sh
docker image inspect "$image" >/dev/null
for pkg in engine engine/ir engine/parser engine/ruleset engine/yamlcheck engine/pipeline engine/renderer netguard ratelimit httpapi app ctl store config submeta; do
 name=${pkg//\//-}
 CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c "./internal/$pkg" -o "$work/$name.test"
done
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c ./cmd/subweb -o "$work/command.test"
chmod 755 "$work"/*.test
run_check() {
 local stage=$1 pkg=$2 pattern=$3 ceiling=$4 runs=${5:-1}
 local name=${pkg//\//-}
 printf '\nR51 stage=%s package=%s ceiling=%s selector=%s\n' "$stage" "$pkg" "$ceiling" "$pattern"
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
     run_check 1 "$pkg" "^${test_name}$/^${part}$" 262144000
    done;;
   TestR48YAMLLarge)
    for part in single four base64 block valid; do
     run_check 1 "$pkg" "^${test_name}$/^${part}$" 262144000
    done;;
   *) run_check 1 "$pkg" "^${test_name}$" 262144000;;
  esac
 done <<< "$names"
}
# Run each new fixture in its own cgroup, keeping attack peaks independent.
for mode in inline remote remote-preserve; do
 for workers in 1 4; do
  run_check 1 engine "^TestR51AliasConversion$/^${mode}$/^${workers}$" 262144000
 done
done
for target in v2rayn v2rayng mixed shadowrocket surge6 loon quanx; do
 for workers in 1 4; do
  run_check 1 engine "^TestR51ExtraAmplification$/^${target}$/^${workers}$" 262144000
 done
done
for pkg in engine/ir engine/yamlcheck engine/parser engine/renderer engine/ruleset httpapi netguard app ctl; do
 names=$(go test "./internal/$pkg" -list '^TestR51' | sed -n '/^TestR51/p')
 while IFS= read -r test_name; do
  [[ -n $test_name ]] || continue
  run_check R51 "$pkg" "^${test_name}$" 262144000
 done <<< "$names"
done

run_check R51 command '^TestR51MigrationReaderCancellation$' 262144000

# Retain the PRD implementation order in the acceptance run.
run_check 1 engine/parser '^TestR50(YAML|MaximumLegitimateSubscription)' 262144000 3
run_check 1 engine/ruleset '^TestR50' 262144000 3
run_check 1 engine '^TestR50' 262144000 3
run_check 1 engine/yamlcheck '^TestR50' 262144000
run_history engine/parser
run_history engine/ruleset
run_history engine
for pkg in engine/ir engine/renderer config ctl httpapi netguard submeta; do
 run_history "$pkg"
done
run_check 2 engine/parser '^TestR50Node' 262144000
run_check 2 engine/pipeline '^TestR50' 262144000
run_check 2 engine/renderer '^TestR50YAML' 262144000
run_check 2 engine/renderer '^TestR50LargeYAML' 262144000
run_check 2 engine/renderer '^TestR50Maximum' 262144000
run_check 3 netguard '^TestR50' 262144000
run_check 3 ratelimit '^TestR50' 262144000
run_check 3 httpapi '^TestR50' 262144000
run_check 4 app '^TestR50' 262144000
run_check 4 ctl '^TestR50' 262144000
run_check 4 store '^TestR50' 262144000
run_check 4 store '^TestOpenLargeDatabaseIsCheap$' 262144000 3
run_check 4 command '^TestR4[789]' 262144000
printf '\nR51 resource acceptance passed all four stages\n'

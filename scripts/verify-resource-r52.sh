#!/usr/bin/env bash
# Cross-compile tests, then run synthetic fixtures in isolated 1 GiB containers.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r52.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
: > "$work/covered.tsv"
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
 printf '\nR52 stage=%s package=%s ceiling=%s selector=%s\n' "$stage" "$pkg" "$ceiling" "$pattern"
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
 printf '%s\t%s\n' "$pkg" "$pattern" >> "$work/covered.tsv"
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
# Run R52 cases separately so attack and legitimate peaks remain attributable.
for mode in inline remote; do
 for workers in 1 4; do
  ceiling=262144000
  if [[ $workers == 1 ]]; then ceiling=157286400; fi
  run_check 1 engine "^TestR52ScalarAmplification$/^$mode$/^$workers$" "$ceiling"
 done
done
for target in surge6 loon quanx v2rayn; do
 ceiling=262144000
 if [[ $target == v2rayn ]]; then ceiling=209715200; fi
 run_check 1 engine "^TestR52ScalarAmplification$/^$target$/^4$" "$ceiling"
done
for fixture in DialerBomb CertificateBomb; do
 for workers in 1 4; do
  run_check 2 engine "^TestR52$fixture$/^$workers$" 157286400
 done
done
for location in dns outbounds endpoints vmess; do
 ceiling=262144000
 if [[ $location == vmess ]]; then ceiling=157286400; fi
 run_check 2 engine "^TestR52JSONBomb$/^$location$" "$ceiling"
done
run_check 2 engine '^TestR52WireGuardBomb$' 157286400
run_check 2 engine '^TestR52FakeIPRegexConversion$' 262144000
for pkg in engine/ir engine/parser engine/renderer engine/yamlcheck httpapi; do
 names=$(go test "./internal/$pkg" -list '^TestR52' | sed -n '/^TestR52/p')
 while IFS= read -r test_name; do
  [[ -n $test_name ]] || continue
  case "$test_name" in
   TestR52NameCollisions|TestR52FakeIPRegex|TestR52InlineMergeBudget)
    run_check R52 "$pkg" "^$test_name$" 262144000 3 ;;
   *) run_check R52 "$pkg" "^$test_name$" 262144000 ;;
  esac
 done <<< "$names"
done
run_check 3 command '^TestR52OSPipeCancellation$' 262144000
run_check 3 ctl '^TestR52ExecRunnerGroups$' 262144000
run_check 2 engine '^TestR52NodeListDNSReleased$' 262144000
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
# Each target is a separate legitimate conversion. Avoid measuring retained
# heap from three sequential format conversions as a single input fixture.
for target in clash singbox surge6; do
 run_check 2 engine/renderer "^TestR50MaximumLegitimatePlan$/^$target$" 262144000
done
run_check 3 netguard '^TestR50' 262144000
run_check 3 ratelimit '^TestR50' 262144000
run_check 3 httpapi '^TestR50' 262144000
run_check 4 app '^TestR50' 262144000
run_check 4 ctl '^TestR50' 262144000
run_check 4 store '^TestR50' 262144000
run_check 4 store '^TestOpenLargeDatabaseIsCheap$' 262144000 3
run_check 4 command '^TestR4[789]' 262144000

# Cover every remaining historical test once. The explicit cases above split
# large adversarial subtests into independent cgroups. Match their root names
# here so they are not rerun as one combined memory measurement.
for pkg in engine engine/ir engine/parser engine/ruleset engine/yamlcheck engine/pipeline engine/renderer netguard ratelimit httpapi app ctl store config submeta command; do
 if [[ $pkg == command ]]; then package=./cmd/subweb; else package=./internal/$pkg; fi
 names=$(go test "$package" -list '^TestR(47|48|49|50|51)' | sed -n '/^TestR[45]/p')
 while IFS= read -r test_name; do
  [[ -n $test_name ]] || continue
  covered=false
  while IFS=$'\t' read -r old_pkg old_pattern; do
   [[ $old_pkg == "$pkg" ]] || continue
   root=${old_pattern%%/*}
   if [[ $test_name =~ $root ]]; then covered=true; break; fi
  done < "$work/covered.tsv"
  if ! $covered; then run_check history "$pkg" "^$test_name$" 262144000; fi
 done <<< "$names"
done
run_check R52 engine '^TestR52(NodeFieldErrorMapping|RenderPlanCancellation)$' 262144000
printf '\nR52 resource acceptance passed all four stages\n'

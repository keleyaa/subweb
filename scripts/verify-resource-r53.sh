#!/usr/bin/env bash
# Run R53 fixtures in independent, offline Linux memory cgroups.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-resource-r53.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
chmod 755 "$work"
arch=$(docker info --format '{{.Architecture}}')
case "$arch" in
  aarch64|arm64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo "unsupported Docker architecture $arch" >&2; exit 1 ;;
esac
docker image inspect "$image" >/dev/null
for pkg in engine engine/ir engine/parser engine/renderer engine/ruleset engine/pipeline engine/yamlcheck httpapi ctl app; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c "./internal/$pkg" -o "$work/${pkg//\//-}.test"
done
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c ./cmd/subweb -o "$work/command.test"
chmod 755 "$work"/*.test

run_check() {
  local pkg=$1 selector=$2 ceiling=$(( $3 * 1048576 ))
  printf '\nR53 package=%s ceiling=%s selector=%s\n' "$pkg" "$ceiling" "$selector"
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
      /check.test -test.v -test.run "$1" -test.count=1 -test.timeout=180s > /tmp/test.log 2>&1 || result=$?
      cat /tmp/test.log
      if test "$result" = 0 && grep -q "r53_timing_ns=" /tmp/test.log; then
        for run in 2 3; do
          /check.test -test.v -test.run "$1" -test.count=1 -test.timeout=180s > "/tmp/test-$run.log" 2>&1 || result=$?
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
      test "$peak" -lt "$2"
    ' resource-test "$selector" "$ceiling"
}

run_owner_check() {
  printf '\nR53 Linux root ownership acceptance\n'
  docker run --rm --pull never --network none --read-only --cap-drop ALL \
    --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \
    --security-opt no-new-privileges --memory 1g --memory-swap 1g --cpus 1 --pids-limit 256 \
    --user 0:0 --no-healthcheck \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=64m,mode=1777 \
    --mount "type=bind,src=$work/app.test,dst=/check.test,readonly" \
    --entrypoint /bin/sh "$image" -ec '
      cd /sys/fs/cgroup
      test "$(id -u)" = 0
      test "$(cat memory.max)" = 1073741824
      test "$(cat memory.swap.max)" = 0
      test "$(cat cpu.max)" = "100000 100000"
      test "$(cat pids.max)" = 256
      /check.test -test.v -test.run "^TestR53RestoreExistingOwnership$" -test.count=1 -test.timeout=60s > /tmp/owner.log 2>&1
      cat /tmp/owner.log
      peak=$(cat memory.peak)
      echo "memory.peak=$peak"
      cat memory.events
      grep -q "^--- PASS: TestR53RestoreExistingOwnership" /tmp/owner.log
      grep -qx "oom 0" memory.events
      grep -qx "oom_kill 0" memory.events
      test "$peak" -lt 104857600
    ' r53-owner-test
}

for mode in subscription ruleset both; do
  run_check engine "^TestR53BlockScalarBoundaries$/^$mode$" 100
done
run_check engine '^TestR53SurgeDNSResources$' 150
for mode in ports ech; do
  run_check engine "^TestR53ScalarCollectionResources$/^$mode$" 150
done
run_check engine/parser '^TestR53YAMLFieldTraversalBudget$' 100
run_check engine/parser '^TestR53Base64WhitespaceResources$' 150
run_check engine/parser '^TestR53SingBoxDecodedContainers$' 32
run_check engine/parser '^TestR53UnknownDNSTokenBudget$' 32
run_check engine/renderer '^TestR53ProxyPolicyResources$' 100
run_check engine/renderer '^TestR52JSONStreaming$' 160
run_check engine '^TestR53RenderResources$/^singbox$' 450
run_check engine '^TestR53RenderResources$/^v2rayn$' 350
run_check engine/renderer '^TestR53FullPlanBudget$' 150
run_check engine/renderer '^TestR51TextCompatibility$' 150
run_check engine/renderer '^TestR53(MieruRenderValidation|FakeIPLiteralMode)$' 100

run_check engine '^TestR53(MihomoInvalidUTF8Conversion|DNSHostsAcrossSources|YAMLTraversalCancellation)$' 100
run_check engine/parser '^TestR53(SingBoxSectionShapes|NodeIsolation|DirectNetworkTypeLimit)$' 100
run_check engine/parser '^TestR53(RejectedDialerNameOverflow|DNSHostEarlyBudget)$' 100
run_check engine/ir '^TestR53' 100
run_check engine/yamlcheck '^TestR53' 100
run_check engine/ruleset '^TestR53' 100
run_check engine/pipeline '^TestR53' 100
run_check httpapi '^TestR53' 100
run_check ctl '^TestR53' 100
run_check command '^TestR53CommandSignals$' 100
run_owner_check
printf '\nR53 resource acceptance passed\n'

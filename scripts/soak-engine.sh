#!/usr/bin/env bash
# Isolated engine resource test. Record stdout and stderr externally for evidence.
# Usage: bash scripts/soak-engine.sh SOURCE_DIR LOCAL_IMAGE [--compile-only]
set -euo pipefail
[[ $# -ge 2 && $# -le 3 ]] || { echo 'usage: soak-engine.sh SOURCE_DIR LOCAL_IMAGE [--compile-only]' >&2; exit 2; }
source_dir=$(cd "$1" && pwd -P)
image=$2
mode=${3:-}
[[ -z $mode || $mode == --compile-only ]] || { echo 'unknown option' >&2; exit 2; }
case $(uname -m) in arm64|aarch64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; *) echo 'unsupported host architecture' >&2; exit 2 ;; esac
workspace=$(mktemp -d "${TMPDIR:-/tmp}/subweb-soak39.XXXXXXXX")
container_id=''
cleanup() {
  if [[ -n $container_id ]]; then docker rm -f "$container_id" >/dev/null 2>&1 || true; fi
  rm -rf -- "$workspace"
}
trap cleanup EXIT
(cd "$source_dir" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOPROXY=off go test -tags subweb_soak -c -o "$workspace/engine.test" ./internal/engine)
if [[ $mode == --compile-only ]]; then echo "offline test compilation passed for linux/$arch"; exit 0; fi
# The specified local image is used only as a root filesystem. Its entrypoint and health
# check are disabled, so this evaluates the engine test and resource limits.
chmod 755 "$workspace/engine.test"
container_id=$(docker create --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges --memory 1g --cpus 1 --pids-limit 256 --no-healthcheck --mount "type=bind,src=$workspace/engine.test,dst=/engine.test,readonly" -e GOMAXPROCS=4 --entrypoint /engine.test "$image" -test.v -test.run '^TestResourceSoakR39$' -test.timeout 420s)
docker start "$container_id" >/dev/null
while [[ $(docker inspect -f '{{.State.Running}}' "$container_id") == true ]]; do
  docker stats --no-stream --format '{{.MemUsage}} | {{.CPUPerc}} | {{.PIDs}}' "$container_id" || true
  sleep 10
done
state=$(docker inspect -f '{{.State.ExitCode}} {{.State.OOMKilled}}' "$container_id")
docker logs "$container_id"
printf 'exit and OOMKilled %s\n' "$state"
[[ $state == '0 false' ]]

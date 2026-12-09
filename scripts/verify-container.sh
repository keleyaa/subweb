#!/bin/sh
set -eu

image=${1:-subweb:verify}
subconverter_image=${2:-subweb-subconverter:verify}
container="subweb-verify-$$"
subconverter_container="subweb-subconverter-verify-$$"

cleanup() {
  docker rm -f "$container" "$subconverter_container" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

docker build --check --file Dockerfile .
docker build --file Dockerfile --tag "$image" .
docker build --check --file Dockerfile.subconverter .
docker build --file Dockerfile.subconverter --tag "$subconverter_image" .

[ "$(docker image inspect --format '{{.Config.User}}' "$image")" = '65532:65532' ] || {
  printf 'Gateway image must declare the distroless non-root user\n' >&2
  exit 1
}
[ "$(docker image inspect --format '{{.Config.User}}' "$subconverter_image")" = '101:101' ] || {
  printf 'SubConverter image must declare non-root user 101:101\n' >&2
  exit 1
}

docker run -d --name "$container" \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges:true \
  -e APP_DOMAIN='app.example.com' \
  -e API_DOMAIN='api.example.com' \
  -e API_URL='https://api.example.com' \
  -e SHORT_LINKS_ENABLED=false \
  -e CUSTOM_BACKEND_ENABLED=false \
  -e SUBCONVERTER_UPSTREAM='http://127.0.0.1:25500' \
  "$image" >/dev/null

docker run -d --name "$subconverter_container" \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges:true \
  --tmpfs /run/subconverter:uid=101,gid=101,mode=0700 \
  -e MANAGED_CONFIG_PREFIX='https://api.example.com' \
  -e HTTPS_PROXY='http://127.0.0.1:25502' \
  "$subconverter_image" >/dev/null

for target_container in "$container" "$subconverter_container"; do
  attempt=0
  status=missing
  while [ "$attempt" -lt 30 ]; do
    status=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}missing{{end}}' "$target_container")
    [ "$status" = healthy ] && break
    [ "$status" = unhealthy ] && {
      docker logs "$target_container" >&2
      exit 1
    }
    attempt=$((attempt + 1))
    sleep 1
  done
  [ "$status" = healthy ] || {
    docker logs "$target_container" >&2
    printf 'Container healthcheck did not pass before timeout: %s\n' "$target_container" >&2
    exit 1
  }
  [ "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$target_container")" = true ] || {
    printf 'Container must use a read-only root filesystem: %s\n' "$target_container" >&2
    exit 1
  }
  [ "$(docker inspect --format '{{json .HostConfig.CapDrop}}' "$target_container")" = '["ALL"]' ] || {
    printf 'Container must drop all Linux capabilities: %s\n' "$target_container" >&2
    exit 1
  }
  case "$(docker inspect --format '{{json .HostConfig.SecurityOpt}}' "$target_container")" in
    *no-new-privileges*) ;;
    *)
      printf 'Container must enable no-new-privileges: %s\n' "$target_container" >&2
      exit 1
      ;;
  esac
done

printf 'Container verification passed: %s, %s\n' "$image" "$subconverter_image"

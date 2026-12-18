#!/usr/bin/env bash
# Exercise the already-built local image using local fixtures and an ephemeral database.
set -euo pipefail

if [[ $# != 1 || -z $1 || $1 == -* ]]; then
  echo 'usage: bash scripts/smoke-container.sh IMAGE' >&2
  exit 2
fi
for tool in docker curl jq; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done

app=studio.example.test
api=api.example.test
cid=''
cleanup() {
  if [[ -n $cid ]]; then
    docker stop --time 5 "$cid" >/dev/null || true
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
cid=$(docker run --pull never --rm -d --read-only --cap-drop ALL \
  --security-opt no-new-privileges --tmpfs /tmp:rw,noexec,nosuid,size=64m \
  -p 127.0.0.1::8080 -e LISTEN_ADDR=0.0.0.0:8080 -e APP_DOMAIN="$app" \
  -e API_DOMAIN="$api" -e API_URL="https://$api" -e SHORT_LINKS_ENABLED=false \
  -e MANAGED_SUBSCRIPTIONS_ENABLED=false "$1")
binding=$(docker port "$cid" 8080/tcp)
[[ $binding =~ ^127\.0\.0\.1:[0-9]+$ ]] || { echo 'expected one loopback port' >&2; exit 1; }
get() {
  local host=$1 path=$2
  shift 2
  curl -q --noproxy '*' --fail --silent --show-error --max-time 5 \
    --header "Host: $host" "$@" "http://$binding$path"
}

for ((attempt=1; attempt<=45; attempt++)); do
  if [[ $(get "$app" /readyz 2>/dev/null) == ready ]]; then
    break
  fi
  sleep 1
done
[[ $(get "$app" /readyz) == ready && $(get "$api" /healthz) == ok ]]
docker exec "$cid" /subweb healthcheck
index=$(get "$app" /)
[[ $index =~ src=\"(/assets/[a-zA-Z0-9_.-]+\.js)\" ]] || { echo 'no embedded script' >&2; exit 1; }
asset=$(get "$app" "${BASH_REMATCH[1]}")
[[ -n $asset && $asset != *'<html'* ]]
config=$(get "$app" /conf/config.js)
[[ $config == *'window.__SUBWEB_CONFIG__'* && $config == *"https://$api"* ]]

# A literal fixture keeps the conversion independent of DNS and network access.
query=(-G --data-urlencode 'url=ss://YWVzLTEyOC1nY206ZXhhbXBsZQ@node.example.test:443#fixture'
  --data 'target=singbox' --data 'list=true' --header "Origin: https://$app")
get "$api" /sub "${query[@]}" |
  jq -e '(.outbounds | length) == 1 and .outbounds[0].type == "shadowsocks" and .outbounds[0].server == "node.example.test"' >/dev/null
get "$api" /sub "${query[@]}" --data 'inspect=1' |
  jq -e '.inputNodes == 1 and .outputNodes == 1 and .protocolCounts.ss == 1' >/dev/null
echo 'Container health, embedded UI, conversion and inspection passed.'

# Start a second instance with a writable, non-persistent database. Keep all
# traffic on loopback and use synthetic credentials and subscription data.
docker stop --time 5 "$cid" >/dev/null
cid=''
short=short.example.test
secret=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
cid=$(docker run --pull never --rm -d --read-only --cap-drop ALL \
  --security-opt no-new-privileges --tmpfs /tmp:rw,noexec,nosuid,size=64m \
  --tmpfs /data:rw,noexec,nosuid,size=64m,uid=65532,gid=65532,mode=0700 \
  -p 127.0.0.1::8080 -e LISTEN_ADDR=0.0.0.0:8080 -e APP_DOMAIN="$app" \
  -e API_DOMAIN="$api" -e API_URL="https://$api" -e SHORT_DOMAIN="$short" \
  -e SHORT_LINKS_ENABLED=true -e TURNSTILE_ENABLED=false -e IP_HASH_SECRET="$secret" \
  -e MANAGED_SUBSCRIPTIONS_ENABLED=true -e MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN="$secret" "$1")
binding=$(docker port "$cid" 8080/tcp)
[[ $binding =~ ^127\.0\.0\.1:[0-9]+$ ]] || { echo 'expected one loopback port' >&2; exit 1; }
for ((attempt=1; attempt<=45; attempt++)); do
  if [[ $(get "$app" /readyz 2>/dev/null) == ready ]] && \
     [[ $(docker inspect -f '{{.State.Health.Status}}' "$cid") == healthy ]]; then
    break
  fi
  sleep 1
done
[[ $(get "$app" /readyz) == ready && $(docker inspect -f '{{.State.Health.Status}}' "$cid") == healthy ]]
user=$(docker inspect -f '{{.Config.User}}' "$cid")
[[ $user == 65532 || $user == 65532:65532 || $user == nonroot || $user == nonroot:nonroot ]] || {
  echo "unexpected container user: $user" >&2; exit 1;
}
target="https://$api/sub?target=clash&url=https%3A%2F%2Fsample.example.test%2Fsub"
response=$(get "$app" /short-api/links -X POST -H "Origin: https://$app" \
  -H 'Content-Type: application/json' --data "{\"url\":\"$target\"}" -w '\n%{http_code}')
[[ ${response##*$'\n'} == 201 ]] || { echo 'short-link creation failed' >&2; exit 1; }
code=$(printf '%s\n' "${response%$'\n'*}" | jq -er '.code | select(test("^[A-Za-z0-9_-]{4,32}$"))')
redirect=$(get "$short" "/$code" -o /dev/null -w '%{http_code} %{redirect_url}')
[[ $redirect == "302 $target" ]] || { echo 'short-link redirect mismatch' >&2; exit 1; }
response=$(get "$app" /managed-api/links -X POST -H "Origin: https://$app" \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $secret" \
  --data '{"query":"target=clash&url=ss%3A%2F%2FYWVzLTEyOC1nY206ZXhhbXBsZQ%40node.example.test%3A443%23fixture"}' \
  -w '\n%{http_code}')
[[ ${response##*$'\n'} == 201 ]] || { echo 'managed-link creation failed' >&2; exit 1; }
printf '%s\n' "${response%$'\n'*}" | jq -e '.url | contains("/managed/")' >/dev/null
echo 'Container nonroot health, database, short links and managed links passed.'

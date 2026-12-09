#!/bin/sh
set -eu
umask 077

for command in docker curl node openssl grep; do
  command -v "$command" >/dev/null 2>&1 || {
    printf 'Missing command: %s\n' "$command" >&2
    exit 1
  }
done

script_directory=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
project_root=$(CDPATH='' cd -- "$script_directory/.." && pwd -P)
version_lock_file=$project_root/deploy/versions.lock.json

# This verifier owns every variable in its temporary Compose environment.
unset \
  APP_DOMAIN API_DOMAIN API_URL SHORT_DOMAIN \
  SHORT_LINKS_ENABLED CUSTOM_BACKEND_ENABLED TURNSTILE_ENABLED \
  CONVERSION_RATE_LIMIT CONVERSION_RATE_WINDOW_SECONDS \
  SUBWEB_PORT IP_HASH_SECRET TURNSTILE_SITE_KEY TURNSTILE_SECRET_KEY \
  SHORT_LINK_DB_PATH SHORT_LINK_TTL_SECONDS SUBCONVERTER_IMAGE
unset LINKVIREL_IMAGE REDIS_IMAGE LINKVIREL_API_TOKEN SHORTLINK_REDIS_PASSWORD LINKVIREL_ENV_FILE

temporary_directory=$(mktemp -d "${TMPDIR:-/tmp}/subweb-unified-smoke.XXXXXX")
project_name=subweb-unified-smoke-$(openssl rand -hex 6)
compose_files=$project_root/compose.yaml:$project_root/compose.shortlinks.yaml:$project_root/compose.test.yaml
env_file=$temporary_directory/stack.env
host_port=$(node -e 'const n=require("node:net");const s=n.createServer();s.listen(0,"127.0.0.1",()=>{process.stdout.write(String(s.address().port));s.close()})')
ip_hash_secret=$(openssl rand -hex 32)
linkvirel_api_token=$(openssl rand -hex 32)
shortlink_redis_password=$(openssl rand -hex 32)
linkvirel_env_file=$temporary_directory/linkvirel.env
cat > "$linkvirel_env_file" <<EOF
LINKVIREL_CORS_ENABLED=false
LINKVIREL_PUBLIC_BASE_URLS='["https://short.test"]'
LINKVIREL_REDIS_HOST=redis
LINKVIREL_REDIS_PORT=6379
LINKVIREL_REDIS_DB=0
LINKVIREL_REDIS_PASSWORD=$shortlink_redis_password
LINKVIREL_PORT=28765
LINKVIREL_API_TOKEN=$linkvirel_api_token
LINKVIREL_SHORT_TTL_SECS=60
LINKVIREL_REDIRECT_STATUS=302
LINKVIREL_CACHE_CAPACITY=5000
LINKVIREL_REDIS_CONNECTIONS=2
LINKVIREL_REDIS_MAX_INFLIGHT=256
LINKVIREL_MAX_CONCURRENT_REQUESTS=512
LINKVIREL_LOG_FILTER=warn,linkvirel=info
EOF
chmod 0444 "$linkvirel_env_file"

cleanup() {
  COMPOSE_FILE=$compose_files COMPOSE_ENV_FILES=$env_file COMPOSE_PROJECT_NAME=$project_name \
    docker compose down --volumes --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$temporary_directory"
}
trap cleanup EXIT HUP INT TERM

fail() {
  printf 'Unified stack verification failed: %s\n' "$1" >&2
  exit 1
}

node "$project_root/scripts/verify-version-locks.mjs" "$version_lock_file" >/dev/null
locked_images=$(node "$project_root/scripts/runtime-image-contract.mjs" env --lock "$version_lock_file") \
  || fail 'unable to read locked production images.'

{
  printf '%s\n' \
    'APP_DOMAIN=app.test' \
    'API_DOMAIN=api.app.test' \
    'API_URL=https://api.app.test' \
    'SHORT_DOMAIN=short.test' \
    'SHORT_LINKS_ENABLED=true' \
    'CUSTOM_BACKEND_ENABLED=true' \
    'TURNSTILE_ENABLED=false' \
    'TURNSTILE_SITE_KEY=smoke-site-key' \
    'TURNSTILE_SECRET_KEY=smoke-secret-key' \
    'SHORT_LINK_TTL_SECONDS=60' \
    "LINKVIREL_API_TOKEN=$linkvirel_api_token" \
    "SHORTLINK_REDIS_PASSWORD=$shortlink_redis_password" \
    'CONVERSION_RATE_LIMIT=1' \
    'CONVERSION_RATE_WINDOW_SECONDS=60' \
    "SUBWEB_PORT=$host_port" \
    "IP_HASH_SECRET=$ip_hash_secret" \
    'SUBCONVERTER_IMAGE=subweb-subconverter:local'
  printf '%s\n' "$locked_images" | grep -v '^SUBCONVERTER_IMAGE='
} > "$env_file"
chmod 0600 "$env_file"

export COMPOSE_FILE="$compose_files"
export COMPOSE_ENV_FILES="$env_file"
export COMPOSE_PROJECT_NAME="$project_name"
export LINKVIREL_ENV_FILE="$linkvirel_env_file"

request() {
  host=$1
  method=$2
  path=$3
  shift 3
  curl --connect-timeout 5 --max-time 20 --silent --output "$temporary_directory/body" \
    --write-out '%{http_code}' \
    --header "Host: $host" \
    --request "$method" \
    "http://127.0.0.1:$host_port$path" "$@"
}

assert_status() {
  actual=$1
  expected=$2
  label=$3
  [ "$actual" = "$expected" ] || fail "$label returned $actual, expected $expected."
}

assert_services_healthy() {
  docker compose ps --status running --services | sort > "$temporary_directory/services"
  if [ "$#" -gt 0 ]; then
    printf '%s\n' "$@" | sort > "$temporary_directory/expected-services"
  else
    printf '%s\n' gateway linkvirel redis subconverter | sort > "$temporary_directory/expected-services"
  fi
  cmp -s "$temporary_directory/services" "$temporary_directory/expected-services" \
    || fail 'unexpected service inventory or unhealthy service.'
}

printf '%s\n' 'unified stack: starting'
docker compose up -d --build --remove-orphans --wait >/dev/null
assert_services_healthy

printf '%s\n' 'unified stack: routing'
assert_status "$(request app.test GET /healthz)" 200 'gateway health check'
assert_status "$(request app.test GET /)" 200 'application shell'
assert_status "$(request api.app.test GET /healthz)" 200 'API host health check'
assert_status "$(request app.test GET /no-such-route)" 404 'unknown route'

printf '%s\n' 'unified stack: short links'
created=$(request app.test POST /short-api/links \
  --header 'Content-Type: application/json' \
  --data '{"url":"https://example.com/unified-smoke"}')
assert_status "$created" 201 'short-link create'
short_code=$(node -e '
const fs = require("node:fs");
const payload = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
if (typeof payload.code !== "string" || typeof payload.shortUrl !== "string") process.exit(1);
if (payload.shortUrl !== "https://short.test/" + payload.code) process.exit(1);
process.stdout.write(payload.code);
' "$temporary_directory/body") || fail 'short-link create response is invalid.'

assert_status "$(request short.test GET "/$short_code")" 302 'short-link resolve'

printf '%s\n' 'unified stack: restart persistence'
docker compose restart gateway >/dev/null
docker compose up -d --wait >/dev/null
assert_services_healthy
assert_status "$(request short.test GET "/$short_code")" 302 'short-link after gateway restart'

printf '%s\n' 'unified stack: expiry'
sleep 61
assert_status "$(request short.test GET "/$short_code")" 404 'short-link expiry'

printf '%s\n' 'unified stack: secret hygiene'
if docker compose logs --no-log-prefix gateway 2>/dev/null | grep -q "$ip_hash_secret"; then
  fail 'gateway logs exposed the IP hash secret.'
fi

printf '%s\n' 'unified stack: disabled profile'
docker compose down --volumes --remove-orphans >/dev/null
compose_files=$project_root/compose.yaml
env_file=$temporary_directory/disabled.env
project_name=subweb-unified-disabled-$(openssl rand -hex 6)
{
  printf '%s\n' \
    'APP_DOMAIN=app.test' \
    'API_DOMAIN=api.app.test' \
    'API_URL=https://api.app.test' \
    'CONVERSION_RATE_LIMIT=20' \
    'SUBCONVERTER_IMAGE=subweb-subconverter:local' \
    "SUBWEB_PORT=$host_port"
} > "$env_file"
chmod 0600 "$env_file"
export COMPOSE_FILE="$compose_files"
export COMPOSE_ENV_FILES="$env_file"
export COMPOSE_PROJECT_NAME="$project_name"
export LINKVIREL_ENV_FILE="$linkvirel_env_file"

docker compose up -d --build --remove-orphans --wait >/dev/null
assert_services_healthy gateway subconverter
assert_status "$(request app.test GET /healthz)" 200 'disabled profile health check'
assert_status "$(request app.test GET /short-api/links)" 404 'disabled profile short-link route'

printf '%s\n' 'unified stack: conversion and repeat retrieval'
docker compose exec -T --user 101:101 subconverter grep -Fxq 'proxy_subscription = "SYSTEM"' /base/pref.subweb.toml \
  || fail 'SubConverter must use the Gateway proxy for remote subscriptions.'
docker compose exec -T --user 101:101 subconverter grep -Fxq 'surfboard_policy_path = false' /base/pref.subweb.toml \
  || fail 'Surfboard must not use the original subscription as its policy-path.'
node_fixture='ss://YWVzLTEyOC1nY206c3ludGhldGlj@192.0.2.10:8388#fixture-node'
for attempt in initial refresh; do
  for target in clash stash 'surge&ver=6' singbox shadowrocket surfboard; do
    format=${target%%&*}
    if [ "$attempt" = refresh ] && { [ "$format" = surge ] || [ "$format" = surfboard ]; }; then
      managed_refresh=$(node -e '
const fs = require("node:fs");
const [, address] = fs.readFileSync(process.argv[1], "utf8").split("\n", 1)[0].split(/\s+/u);
const url = new URL(address);
if (url.origin !== "https://api.app.test" || url.pathname !== "/sub") process.exit(1);
process.stdout.write(url.pathname + url.search);
' "$temporary_directory/$format-initial") || fail "invalid $format refresh URL."
      assert_status "$(request api.app.test GET "$managed_refresh")" 200 "$format managed refresh"
    else
      assert_status "$(request api.app.test GET "/sub?target=$target" --get --data-urlencode "url=$node_fixture")" \
        200 "$format $attempt"
    fi
    mv "$temporary_directory/body" "$temporary_directory/$format-$attempt"
  done
done
assert_status "$(request api.app.test GET '/sub?target=clash' --get \
  --data-urlencode 'url=hysteria2://synthetic@192.0.2.20:443?sni=hy2.example.test#fixture-hy2')" 200 'Hysteria 2 node'
grep -E 'name: fixture-hy2.*type: hysteria2' "$temporary_directory/body" >/dev/null || fail 'Hysteria 2 node missing from Mihomo output.'
# shellcheck disable=SC2016
node -e '
const assert = require("node:assert/strict");
const fs = require("node:fs");
const dir = process.argv[1];
for (const attempt of ["initial", "refresh"]) {
  const read = (format) => fs.readFileSync(`${dir}/${format}-${attempt}`, "utf8");
  for (const format of ["clash", "stash"]) {
    const config = require("yaml").parse(read(format));
    for (const key of ["Proxy", "Proxy Group", "Rule"]) assert.ok(!(key in config), `${format}: legacy ${key}`);
    assert.deepEqual(config.proxies.map(p => [p.name, p.server, p.port]), [["fixture-node", "192.0.2.10", 8388]]);
    const policies = new Set(["fixture-node", "DIRECT", "REJECT", ...config["proxy-groups"].map(g => g.name)]);
    for (const group of config["proxy-groups"]) {
      assert.ok(group.proxies?.length, `${format}: empty ${group.name}`);
      for (const member of group.proxies) assert.ok(policies.has(member), `${format}: missing ${member}`);
    }
    assert.ok(config.rules.length > 1);
    assert.match(config.rules.at(-1), /^MATCH,/);
    for (const rule of config.rules) {
      const fields = rule.split(",");
      if (fields.at(-1) === "no-resolve") fields.pop();
      assert.ok(policies.has(fields.at(-1)), `${format}: unresolved ${rule}`);
    }
  }
  for (const format of ["surge", "surfboard"]) {
    const config = read(format);
    const header = config.split("\n", 1)[0];
    assert.match(header, /^#!MANAGED-CONFIG /u);
    const [, url] = header.split(/\s+/u);
    const refresh = new URL(url);
    assert.equal(refresh.origin + refresh.pathname, "https://api.app.test/sub");
    assert.equal(refresh.searchParams.get("target"), format);
    assert.equal(refresh.searchParams.get("ver"), format === "surge" ? "6" : null);
    assert.equal(refresh.searchParams.get("url"), process.argv[2]);
    assert.match(config, /^fixture-node = ss, 192\.0\.2\.10, 8388,/m);
  }
  assert.ok(JSON.parse(read("singbox")).outbounds.some(({ type, tag }) => type === "shadowsocks" && tag === "fixture-node"));
  assert.equal(Buffer.from(read("shadowrocket").trim(), "base64").toString("utf8").trim(), process.argv[2]);
}
' "$temporary_directory" "$node_fixture" || fail 'unexpected conversion output.'

# 不同端点避免重复节点合并影响分组检查。
regional=$(node -e 'process.stdout.write(["US01", "Australia-Sydney", "Russia-Moscow", "HK02"].map((name, i) => `ss://YWVzLTEyOC1nY206c3ludGhldGlj@192.0.2.${10+i}:8388#${name}`).join("|"))')
for format in clash stash; do
  assert_status "$(request api.app.test GET "/sub?target=$format" --get --data-urlencode "url=$regional")" 200 "$format regional groups"
  node -e '
    const assert = require("node:assert/strict");
    const config = require("yaml").parse(require("node:fs").readFileSync(process.argv[1], "utf8"));
    const groups = new Map(config["proxy-groups"].map(g => [g.name, g.proxies]));
    const nodes = name => groups.get(name).filter(n => n !== "手动切换").sort();
    assert.deepEqual(nodes("美国节点"), ["US01"]);
    assert.deepEqual(nodes("香港节点"), ["HK02"]);
    assert.deepEqual(nodes("全部节点"), ["Australia-Sydney", "HK02", "Russia-Moscow", "US01"]);
    assert.ok(!groups.has("其他节点"));
  ' "$temporary_directory/body" || fail "$format regional grouping mismatch."
done

if [ -n "${MIHOMO_BIN:-}${SING_BOX_STABLE_BIN:-}${SING_BOX_PREVIEW_BIN:-}" ]; then
  for binary in "${MIHOMO_BIN:-}" "${SING_BOX_STABLE_BIN:-}" "${SING_BOX_PREVIEW_BIN:-}"; do
    case "$binary" in /*) [ -x "$binary" ] || fail 'native checker is not executable.' ;; *) fail 'provide absolute paths to all native checkers.' ;; esac
  done
  "$MIHOMO_BIN" -v | grep -F 'v1.19.32' >/dev/null || fail 'expected Mihomo v1.19.32.'
  "$SING_BOX_STABLE_BIN" version | grep -Fx 'sing-box version 1.14.7' >/dev/null || fail 'expected sing-box 1.14.7.'
  "$SING_BOX_PREVIEW_BIN" version | grep -Fx 'sing-box version 1.15.0-alpha.16' >/dev/null || fail 'expected sing-box 1.15.0-alpha.16.'
  mkdir -m 700 "$temporary_directory/mihomo"
  for attempt in initial refresh; do
    "$MIHOMO_BIN" -t -d "$temporary_directory/mihomo" -f "$temporary_directory/clash-$attempt"
    "$SING_BOX_STABLE_BIN" check -c "$temporary_directory/singbox-$attempt"
    "$SING_BOX_PREVIEW_BIN" check -c "$temporary_directory/singbox-$attempt"
  done
  printf '%s\n' 'Native client configuration matrix passed.'
fi

assert_status "$(request api.app.test GET '/sub?target=clash&inspect=1' --get --data-urlencode "url=$node_fixture")" 200 'inspection summary'
node -e '
const assert = require("node:assert/strict");
const body = require("node:fs").readFileSync(process.argv[1], "utf8");
const report = JSON.parse(body);
assert.equal(report.inspection, 1);
assert.equal(report.outputStatus, "parsed");
assert.equal(report.sources[0].kind, "nodes");
assert.equal(report.comparison.dns, "unknown");
assert.equal(body.includes("192.0.2.10"), false);
' "$temporary_directory/body"

if [ "${SUBWEB_VERIFY_MANAGED:-0}" = 1 ]; then
  managed_admin=$(openssl rand -hex 32)
  printf 'MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN=%s\n' "$managed_admin" >> "$env_file"
  compose_files="$compose_files:$project_root/compose.managed.yaml"
  export COMPOSE_FILE="$compose_files"
  docker compose up -d --no-build --wait >/dev/null
  managed_request() {
    request app.test POST /managed-api/links \
      --header 'Origin: https://app.test' --header 'Content-Type: application/json' \
      --data-binary "@$temporary_directory/manage.json"
  }
  node -e '
    const [adminToken, fixture] = process.argv.slice(1);
    const conversionUrl = "https://api.app.test/sub?target=surge&ver=6&url=" + encodeURIComponent(fixture);
    process.stdout.write(JSON.stringify({action:"create",adminToken,conversionUrl}));
  ' "$managed_admin" "$node_fixture" > "$temporary_directory/manage.json"
  assert_status "$(managed_request)" 201 'managed subscription publish'
  cp "$temporary_directory/body" "$temporary_directory/published.json"
  access_path() {
    node -e '
      const address = new URL(JSON.parse(require("node:fs").readFileSync(process.argv[1])).url);
      if (address.origin !== "https://api.app.test" || !/^\/managed\/[a-f0-9]{64}$/u.test(address.pathname)) process.exit(1);
      process.stdout.write(address.pathname);
    ' "$1"
  }
  managed_path=$(access_path "$temporary_directory/published.json") || fail 'managed address is invalid.'
  assert_status "$(request api.app.test GET "$managed_path")" 200 'managed first pull'
  grep -F "#!MANAGED-CONFIG https://api.app.test$managed_path" "$temporary_directory/body" >/dev/null \
    || fail 'Surge management header did not preserve the managed URL.'
  assert_status "$(request app.test GET "$managed_path")" 404 'APP host cannot pull managed subscriptions'
  docker compose restart gateway >/dev/null
  docker compose up -d --no-build --wait >/dev/null
  managed_action() {
    node -e '
      const [file, action] = process.argv.slice(1);
      const {ownerToken} = JSON.parse(require("node:fs").readFileSync(file));
      process.stdout.write(JSON.stringify({action,ownerToken}));
    ' "$temporary_directory/published.json" "$1" > "$temporary_directory/manage.json"
  }
  managed_action status
  assert_status "$(managed_request)" 200 'managed status after Gateway restart'
  node -e '
    const state = JSON.parse(require("node:fs").readFileSync(process.argv[1]));
    if (state.lastResult !== "live" || state.lastSuccess <= 0 || state.ownerToken || state.snapshotEnabled) process.exit(1);
  ' "$temporary_directory/body"
  managed_action rotate
  assert_status "$(managed_request)" 200 'managed URL rotation'
  rotated_path=$(access_path "$temporary_directory/body") || fail 'rotated address is invalid.'
  assert_status "$(request api.app.test GET "$managed_path")" 404 'old managed URL after rotation'
  assert_status "$(request api.app.test GET "$rotated_path")" 200 'new managed URL after rotation'
  managed_action revoke
  assert_status "$(managed_request)" 200 'managed revoke'
  assert_status "$(request api.app.test GET "$rotated_path")" 404 'revoked managed URL'
  if docker compose logs --no-log-prefix gateway 2>/dev/null | grep -q "$managed_admin"; then
    fail 'gateway logs exposed the managed publisher token.'
  fi
  printf '%s\n' 'Managed subscription integration passed.'
fi

docker compose down --volumes --remove-orphans >/dev/null
printf '%s\n' 'Unified production stack verification passed.'

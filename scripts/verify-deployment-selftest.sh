#!/usr/bin/env bash
# Verify the verification script and exercise negative fixtures.
set -euo pipefail
cd "$(dirname "$0")/.."
script=${2:-scripts/verify-deployment.sh}
static_check() {
  local check=$1
  [[ -s $check ]] || { echo 'deployment verifier is empty' >&2; return 1; }
  bash -n "$check" || return 1
  for pattern in 'bash scripts/verify-nginx-r50.sh' 'https_listener() {' 'port+0>65535' 'print "ipv4"' 'print "ipv6"' \
    'systemd_output=$(SYSTEMD_UNIT_PATH="$check_dir/units"' \
    'if [[ -n $systemd_output ]]; then printf' \
    'nginx_directives < deploy/nginx/subweb.conf > "$check_dir/directives.conf" ||' \
    'listener=$(https_listener < "$check_dir/directives.conf") ||' \
    'read -r family https_port <<< "$listener"' \
    '-p "127.0.0.1::$https_port"' 'binding=$(docker port "$container_id" "$https_port/tcp")' \
    'before=$(docker exec "$container_id" awk' \
    'docker exec "$container_id" cat "$probe_log" | awk -v before="$before"' \
    'NR == before + 1 && $2 == "scheme=https" && $3 == "route=other"' \
    '$4 == "status=444" && $5 == "upstream_status=-"' 'exit !ok' \
    'probe_managed_body 114688 502 502' 'probe_managed_body 131072 502 502' 'probe_managed_body 131073 413 -' \
    'NR == rows + 1 && $2 == "scheme=https" && $3 == "route=managed-api"' \
    '$4 == "status=" status && $5 == "upstream_status=" upstream' \
    '[[ $status == "$expected" ]] ||' 'https://$known_host:$port/managed-api/links' \
    "|| { echo 'missing fresh nginx 444 without upstream for unknown Host' >&2; exit 1; }"; do
    grep -Fq -- "$pattern" "$check" || { echo "deployment verifier missing required check $pattern" >&2; return 1; }
  done
  if grep -Eq '(^|[;[:space:]])https_port=' "$check"; then
    echo 'deployment verifier missing required check: parsed port must not be overridden' >&2
    return 1
  fi
  for pattern in 'docker compose.*config --quiet' 'nginx.* -t' 'systemd-analyze verify' \
    'default\[\[:space:\]\]' 'ReadWritePaths' \
    '^[[:space:]]*known_status=\$\(curl .*--noproxy' '^unknown_status=\$\(curl .*--noproxy' \
    '^[[:space:]]*--resolve "\$known_host:\$port:127\.0\.0\.1" "https://\$known_host:\$port/"' \
    '^[[:space:]]*--resolve "\$known_host:\$port:127\.0\.0\.1" -H "Host: \$unknown_host" "https://\$known_host:\$port/".*\|\| unknown_rc=\$\?$' \
    '^\[\[ \$known_status == 502 \]\] \|\| \{ .*exit 1; \}$' \
    '^\[\[ \( \$unknown_rc == 52 \|\| \$unknown_rc == 56 \) && \$unknown_status == 000 \]\] \|\| \{ .*exit 1; \}$'; do
    grep -Eq "$pattern" "$check" || { echo "deployment verifier missing required check $pattern" >&2; return 1; }
  done
}
static_check "$script"
# Never execute a caller-supplied static fixture. The repository parser reads
# only stdin in this mode and requires neither Docker nor a live listener.
if [[ $# -lt 2 ]]; then
  listen_fixture() {
    local expected=$1 got
    got=$(printf '%b' "$2" | bash scripts/verify-deployment.sh --check-listener)
    [[ $got == "$expected" ]] || { echo "listener: expected $expected, got $got" >&2; exit 1; }
  }
  listen_fixture 'ipv4 443' 'server { listen 443 ssl; }'
  listen_fixture 'ipv4 8443' 'server\r\n{\r\n location / { }\r\n listen 8443 ssl\r\n;\r\n}\r\n'
  listen_fixture 'ipv6 8443' 'server{ listen 80; listen [::]:8443 ssl; }'
  listen_fixture 'ipv4 7443' 'server{ listen [::]:8443 ssl; listen *:7443 ssl; }'
  listen_fixture 'ipv4 8443' 'server { set $v "a\nlisten 1111 ssl;\n}\nb"; listen 8443 ssl; }'
  for bad in 'server {}' 'server { listen 80; }' 'server { listen 65536 ssl; }' \
    'server { listen 8443 ssl;' 'server { listen 8443 ssl; } }' 'server { listen 8443 ssl; set $v "abc'; do
    rc=0
    result=$(bash scripts/verify-deployment.sh --check-listener <<< "$bad") || rc=$?
    [[ $rc == 1 && -z $result ]] || { echo 'invalid listener returned a result' >&2; exit 1; }
  done
fi
if [[ ${1:-} == --static ]]; then exit 0; fi
[[ $# == 0 ]] || { echo 'usage: verify-deployment-selftest.sh [--static [script]]' >&2; exit 2; }
for file in scripts/verify-deployment-selftest.sh scripts/verify-nginx-r50.sh scripts/release-tags.sh; do bash -n "$file"; done
base=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/subweb-selftest.XXXXXXXX")
trap 'rm -rf -- "$base"' EXIT
mkdir -p "$base/scripts" "$base/deploy"
cp scripts/verify-deployment.sh scripts/verify-nginx-r50.sh "$base/scripts/"
cp compose.yaml "$base/"
if [[ -f compose.dev.yaml ]]; then cp compose.dev.yaml "$base/"; fi
cp -R deploy/nginx deploy/systemd "$base/deploy/"
(cd "$base" && bash scripts/verify-deployment.sh)
cp "$base/compose.yaml" "$base/compose.good"
sed '/^[[:space:]]*image:.*SUBWEB_IMAGE/d' "$base/compose.good" > "$base/compose.yaml"
if (cd "$base" && bash scripts/verify-deployment.sh); then echo 'broken compose passed' >&2; exit 1; fi
mv "$base/compose.good" "$base/compose.yaml"
cp "$base/deploy/nginx/subweb.conf" "$base/nginx.good"
# Native Linux ownership must remain visible to a container without DAC
# override. macOS shared-file UID translation cannot prove this property.
if [[ $(uname -s) == Linux && $(id -u) != 0 ]]; then
  probe_user=0:0
  security_options=$(docker info --format '{{json .SecurityOptions}}')
  case "$security_options" in
    *rootless*|*userns*) probe_user=65532:65532 ;;
  esac
  mkdir "$base/permissions"
  cat > "$base/permissions/nginx.conf" <<CONF
user root;
pid /tmp/r52-nginx.pid;
error_log stderr;
events {}
http { client_body_temp_path /tmp/body; proxy_temp_path /tmp/proxy; }
CONF
  chmod 644 "$base/permissions/nginx.conf"
  chmod 700 "$base/permissions"
  permission_probe=(docker run --rm --pull never --network none --read-only --user "$probe_user"
    --cap-drop ALL --cap-add NET_BIND_SERVICE --security-opt no-new-privileges
    --tmpfs /tmp:mode=1777 -v "$base/permissions:/check:ro" --entrypoint nginx
    nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2
    -t -c /check/nginx.conf)
  if "${permission_probe[@]}" > "$base/permissions.log" 2>&1; then
    echo "non-owner 0700 permission fixture passed" >&2; exit 1
  fi
  grep -Fq "Permission denied" "$base/permissions.log" || {
    cat "$base/permissions.log" >&2; echo "permission fixture failed at the wrong step" >&2; exit 1
  }
  chmod 755 "$base/permissions"
  "${permission_probe[@]}"
  echo "Native Linux non-owner 0700 rejection and 0755 traversal passed"
fi
for directive in 'keepalive_timeout 50s;' 'client_body_buffer_size 128k;' 'proxy_buffer_size 24k;' 'proxy_buffering on;' 'proxy_max_temp_file_size 0;' 'proxy_buffers 64 128k;' 'proxy_busy_buffers_size 256k;'; do
  grep -Fv "$directive" "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
  if (cd "$base" && bash scripts/verify-nginx-r50.sh) > "$base/r50.log" 2>&1; then
    echo "missing R50 Nginx directive passed $directive" >&2
    exit 1
  fi
  grep -Fq "missing $directive" "$base/r50.log" || { cat "$base/r50.log" >&2; echo 'R50 Nginx fixture failed at the wrong step' >&2; exit 1; }
done
# Check both the normalized static gate and the actual runtime probe.
for setting in body buffering; do
  if [[ $setting == body ]]; then
    sed 's/client_body_buffer_size 128k;/client_body_buffer_size 8k; # client_body_buffer_size 128k;/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
    expected='POST probe failed'
  else
    sed 's/proxy_buffering on;/proxy_buffering off; # proxy_buffering on;/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
    expected='upstream was held by slow client'
  fi
  if (cd "$base" && bash scripts/verify-nginx-r50.sh) > "$base/negative.log" 2>&1; then
    echo "commented $setting directive passed" >&2; exit 1
  fi
  grep -Fq 'missing ' "$base/negative.log" || { cat "$base/negative.log"; exit 1; }
  if (cd "$base" && bash scripts/verify-nginx-r50.sh --runtime-only) > "$base/negative.log" 2>&1; then
    echo "runtime $setting regression passed" >&2; exit 1
  fi
  grep -Fq "$expected" "$base/negative.log" || { cat "$base/negative.log"; exit 1; }
  echo "Rejected static and runtime $setting regressions"
done
cp "$base/nginx.good" "$base/deploy/nginx/subweb.conf"
# Listener parameters following ssl remain valid for the runtime probe.
sed 's/listen 443 ssl;/listen 443 ssl default_server;/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
(cd "$base" && bash scripts/verify-nginx-r50.sh)
cp "$base/nginx.good" "$base/deploy/nginx/subweb.conf"
# Reinstating the old body limit must fail at the oversized POST probe.
sed 's/client_max_body_size 128k;/client_max_body_size 8m;/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
if (cd "$base" && bash scripts/verify-deployment.sh) > "$base/body.log" 2>&1; then
  echo 'oversized managed body reached upstream' >&2
  exit 1
fi
grep -Fq 'managed body 131073 bytes: expected 413, got 502' "$base/body.log" || { echo 'body limit fixture failed at the wrong step' >&2; exit 1; }
# Exercise a non-default deployment even when the caller kept the stock port.
sed -E '/^[[:space:]]*listen[[:space:]].*[[:space:]]ssl[[:space:];]/s/([0-9]+)([[:space:]]+ssl)/8443\2/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
grep -Eq 'listen[[:space:]]+([^[:space:]]*:)?8443[[:space:]]+ssl' "$base/deploy/nginx/subweb.conf" || { echo 'missing 8443 fixture' >&2; exit 1; }
(cd "$base" && bash scripts/verify-deployment.sh)
if grep -Eq 'listen[[:space:]]+\[::\]:8443' "$base/deploy/nginx/subweb.conf"; then
  sed -E '/^[[:space:]]*listen[[:space:]]+((0\.0\.0\.0|\*):)?8443[[:space:]]+ssl/d' "$base/deploy/nginx/subweb.conf" > "$base/v6"
  mv "$base/v6" "$base/deploy/nginx/subweb.conf"
  (cd "$base" && bash scripts/verify-deployment.sh)
fi
sed -E '/^[[:space:]]*listen[[:space:]].*[[:space:]]ssl[[:space:];]/d' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
if (cd "$base" && bash scripts/verify-deployment.sh); then echo 'missing HTTPS listener passed' >&2; exit 1; fi
sed 's/^[[:space:]]*default "";/    default https:\/\/unexpected.example;/' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
if (cd "$base" && bash scripts/verify-deployment.sh); then echo 'broken Host map passed' >&2; exit 1; fi
# Keep the 444 close but suppress only its access log. An empty response
# alone must never count as proof that the unknown Host was rejected.
sed '/^map \$status \$subweb_log_failure {/a\
    444 0;
' "$base/nginx.good" > "$base/deploy/nginx/subweb.conf"
if (cd "$base" && bash scripts/verify-deployment.sh) > "$base/no-444.log" 2>&1; then
  echo 'missing 444 evidence passed' >&2
  exit 1
fi
grep -Fq 'missing fresh nginx 444 without upstream' "$base/no-444.log" || { echo 'missing 444 fixture failed at the wrong step' >&2; exit 1; }
cp "$base/nginx.good" "$base/deploy/nginx/subweb.conf"
printf '\ninvalid_nginx_directive on;\n' >> "$base/deploy/nginx/subweb.conf"
if (cd "$base" && bash scripts/verify-deployment.sh); then echo 'broken nginx passed' >&2; exit 1; fi
mv "$base/nginx.good" "$base/deploy/nginx/subweb.conf"
printf '\nInvalidDirective=yes\n' >> "$base/deploy/systemd/subweb-backup.service"
if (cd "$base" && bash scripts/verify-deployment.sh) > "$base/systemd.log" 2>&1; then
  echo 'broken systemd passed' >&2
  exit 1
fi
grep -Fq 'InvalidDirective' "$base/systemd.log" || { echo 'broken systemd fixture failed at the wrong step' >&2; exit 1; }
# Also verify the static gate itself catches a replaced verifier.
printf '#!/bin/sh\nexit 0\n' > "$base/empty.sh"
if static_check "$base/empty.sh"; then echo 'empty verifier passed' >&2; exit 1; fi
printf 'Deployment negative selftests passed (SUBWEB_IMAGE, nginx, systemd).\n'

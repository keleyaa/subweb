#!/usr/bin/env bash
# Validate deployable templates without starting the application or using real secrets.
set -euo pipefail
# Update with the official multi-platform OCI index digest after inspecting
# docker buildx imagetools inspect nginx:<version>-alpine and rerunning selftest.
readonly NGINX_IMAGE='nginx:1.29.4-alpine@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
cd "$(dirname "$0")/.."
check_unit_paths() {
  local units=$1 root name path expected
  root=$(sed -n 's/^WorkingDirectory=//p' "$units/subweb.service")
  [[ $root == /* && $root != *[[:space:]]* && $root != */ && $root != *'..'* ]] || { echo 'invalid systemd WorkingDirectory' >&2; return 1; }
  for name in subweb.service subweb-backup.service subweb-backup-verify.service; do
    path="$units/$name"
    [[ $(grep -c '^WorkingDirectory=' "$path") == 1 ]] && grep -Fxq "WorkingDirectory=$root" "$path" || return 1
    case $name in
      subweb.service) expected="$root/subweb up --no-pull" ;;
      subweb-backup.service) expected="$root/subweb backup --retention 14" ;;
      subweb-backup-verify.service) expected="$root/subweb verify-backup" ;;
    esac
    [[ $(grep -c '^ExecStart=' "$path") == 1 ]] && grep -Fxq "ExecStart=$expected" "$path" || return 1
    if [[ $name == subweb.service ]]; then
      [[ $(grep -c '^ExecStop=' "$path") == 1 ]] && grep -Fxq "ExecStop=$root/subweb down" "$path" || return 1
    else
      [[ $(grep -c '^ReadWritePaths=' "$path") == 1 ]] && grep -Fxq "ReadWritePaths=$root" "$path" || return 1
    fi
  done
}
# Split the private template at nginx directive boundaries. Keep quoted tokens,
# escapes and variable braces intact, including delimiters in regexes and URLs.
nginx_directives() {
  awk '
    function emit(end) {
      sub(/^[[:space:]]+/, "", stmt)
      sub(/[[:space:]]+$/, "", stmt)
      if (end == "}") {
        if (stmt != "" || depth == 0) exit 1
        --depth
      } else if (stmt == "") exit 1
      printf "%*s%s%s\n", depth, "", stmt, (end == "{" ? " {" : end)
      if (end == "{") ++depth
      stmt=""
    }
    {
      gsub(/\r/, "")
      for (j=1; j<=length($0); ++j) {
        ch=substr($0,j,1)
        if (ch == "\\") {
          # Preserve a trailing backslash before encoding a quoted newline.
          if (quote != "" && j == length($0)) stmt=stmt ch
          stmt=stmt ch substr($0,++j,1)
          continue
        }
        if (quote != "") {
          stmt=stmt ch
          if (ch == quote) quote=""
          continue
        }
        if (ch == "#" && stmt ~ /(^|[[:space:]])$/) break
        if (ch == "\"" || ch == "\047") quote=ch
        if (ch == "{" && stmt ~ /[$]$/) variable=1
        if (!variable && (ch == "{" || ch == "}" || ch == ";")) {
          emit(ch)
        } else {
          stmt=stmt ch
          if (ch == "}") variable=0
        }
      }
      # One physical line per directive for every downstream reader.
      # Nginx decodes the escaped newline inside either quote style.
      if (stmt != "") stmt=stmt (quote != "" ? "\\n" : " ")
    }
    END { if (depth || quote != "" || stmt ~ /[^[:space:]]/) exit 1 }
  '
}

# Only inspect listen directives immediately inside an HTTP server block.
https_listener() {
  awk '
    $NF == "{" {
      if (depth == 0 && NF == 2 && $1 == "server") in_server=1
      ++depth
      next
    }
    $1 == "}" { if (--depth == 0) in_server=0; next }
    in_server && depth == 1 && $1 == "listen" {
      sub(/;$/, "")
      ssl=0
      for (i=3; i<=NF; ++i) if ($i == "ssl") ssl=1
      if (!ssl) next
      port=$2
      sub(/^.*:/, "", port)
      if (port !~ /^[0-9]+$/ || port+0<1 || port+0>65535) { invalid=1; exit 1 }
      if ($2 ~ /^\[::\]:[0-9]+$/ && !v6) v6=port+0
      if ($2 ~ /^((0\.0\.0\.0|\*):)?[0-9]+$/ && !v4) v4=port+0
    }
    END {
      if (invalid) exit 1
      if (v4) print "ipv4",v4
      else if (v6) print "ipv6",v6
      else exit 1
    }
  '
}
if [[ $# == 1 && $1 == --nginx-directives ]]; then
  nginx_directives
  exit
elif [[ $# == 1 && $1 == --check-listener ]]; then
  # A parser can emit a valid listener before detecting broken structure
  # at EOF. Validate the entire stream before publishing any result.
  directives=$(nginx_directives) || exit 1
  https_listener <<< "$directives"
  exit
elif [[ $# == 2 && $1 == --check-unit-paths ]]; then
  check_unit_paths "$2"
  exit
elif [[ $# != 0 ]]; then
  echo 'usage: verify-deployment.sh [--check-unit-paths DIR | --check-listener]' >&2
  exit 2
fi
check_unit_paths deploy/systemd
check_dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/subweb-deploy-check.XXXXXXXX")
container_id=''
cleanup() {
  if [[ -n $container_id ]]; then docker rm -f "$container_id" >/dev/null 2>&1 || true; fi
  rm -rf -- "$check_dir"
}
trap cleanup EXIT
# The release Compose file must reject a missing immutable image reference.
: > "$check_dir/empty-env"
if env -u SUBWEB_IMAGE docker compose --env-file "$check_dir/empty-env" -f compose.yaml config --quiet >/dev/null 2>&1; then
  echo 'compose accepts missing SUBWEB_IMAGE' >&2
  exit 1
fi
printf 'SUBWEB_IMAGE=ghcr.io/example/subweb@sha256:%064d\n' 0 > "$check_dir/env"
docker compose --env-file "$check_dir/env" -f compose.yaml config --quiet
if [[ -f compose.dev.yaml ]]; then
  docker compose --env-file "$check_dir/env" -f compose.dev.yaml config --quiet
fi
nginx_directives < deploy/nginx/subweb.conf > "$check_dir/directives.conf" || { echo 'invalid nginx template structure' >&2; exit 1; }
# Use the site's own map key as the valid SNI and Host. Never consult .env.
known_host=$(awk '/^map \$host \$subweb_https_origin[[:space:]]*\{/ {in_map=1;next} in_map && /^[[:space:]]*}/ {exit} in_map && $1 !~ /^(#|default)/ && NF>=2 {print $1;exit}' "$check_dir/directives.conf")
[[ $known_host =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || { echo 'no concrete HTTPS host' >&2; exit 1; }
awk '/^map \$host \$subweb_https_origin[[:space:]]*\{/ {in_map=1;next} in_map && /^[[:space:]]*}/ {exit} in_map && /^[[:space:]]*default[[:space:]]+"";[[:space:]]*$/ {ok=1} END {exit !ok}' "$check_dir/directives.conf"
listener=$(https_listener < "$check_dir/directives.conf") || { echo 'missing or invalid wildcard HTTPS listen port' >&2; exit 1; }
read -r family https_port <<< "$listener"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=subweb-validation.invalid' \
  -keyout "$check_dir/key.pem" -out "$check_dir/cert.pem" >/dev/null 2>&1
chmod 644 "$check_dir/key.pem" "$check_dir/cert.pem"
# Point only the temporary copy to the synthetic certificate and closed
# upstream. The user's host config and paths are never changed.
sed -E 's|^([[:space:]]*ssl_certificate[[:space:]]+).*;|\1/etc/subweb-check/cert.pem;|; s|^([[:space:]]*ssl_certificate_key[[:space:]]+).*;|\1/etc/subweb-check/key.pem;|' "$check_dir/directives.conf" > "$check_dir/cert-path.conf"
# Replace the complete upstream address in the copied template. This also
# prevents a locally customized upstream from receiving test traffic.
awk '/^upstream subweb_upstream[[:space:]]*\{/ {in_up=1} in_up && /^[[:space:]]*server[[:space:]]+/ {$0="    server 127.0.0.1:1;"; n++} {print} in_up && /^}/ {in_up=0} END {if(n!=1)exit 1}' "$check_dir/cert-path.conf" > "$check_dir/subweb.conf"
cat > "$check_dir/nginx.conf" <<'NGINX'
worker_processes 1;
events { worker_connections 32; }
http { include /etc/nginx/conf.d/subweb.conf; }
NGINX
chmod 644 "$check_dir/subweb.conf" "$check_dir/nginx.conf"
nginx_mounts=(-v "$check_dir/subweb.conf:/etc/nginx/conf.d/subweb.conf:ro" -v "$check_dir/nginx.conf:/etc/nginx/nginx.conf:ro" -v "$check_dir/cert.pem:/etc/subweb-check/cert.pem:ro" -v "$check_dir/key.pem:/etc/subweb-check/key.pem:ro")
docker run --rm --network none --read-only --cap-drop ALL --cap-add CHOWN --security-opt no-new-privileges \
  --tmpfs /var/cache/nginx --tmpfs /var/run --tmpfs /var/log/nginx "${nginx_mounts[@]}" \
  --entrypoint nginx "$NGINX_IMAGE" -t
if [[ $family == ipv6 ]]; then
  # The syntax check above used the original listeners. For an IPv6-only
  # template allow the private container to accept Docker's IPv4 loopback probe.
  sed -E '/^[[:space:]]*listen[[:space:]]+\[::\]:[0-9]+[[:space:]].*ssl/ {
    s/[[:space:]]+ipv6only=(on|off)//g
    s/;/ ipv6only=off;/
  }' "$check_dir/subweb.conf" > "$check_dir/probe.conf"
  chmod 644 "$check_dir/probe.conf"
  nginx_mounts[1]="$check_dir/probe.conf:/etc/nginx/conf.d/subweb.conf:ro"
fi
container_id=$(docker run -d --rm --read-only --cap-drop ALL --cap-add CHOWN --cap-add NET_BIND_SERVICE --cap-add SETUID --cap-add SETGID \
  --security-opt no-new-privileges --tmpfs /var/cache/nginx --tmpfs /var/run --tmpfs /var/log/nginx \
  -p "127.0.0.1::$https_port" "${nginx_mounts[@]}" "$NGINX_IMAGE")
binding=$(docker port "$container_id" "$https_port/tcp")
[[ $binding =~ ^127\.0\.0\.1:([0-9]+)$ ]] || { echo 'unexpected nginx port binding' >&2; exit 1; }
port=${BASH_REMATCH[1]}
known_status=''
for attempt in {1..30}; do
  known_status=$(curl -q --noproxy '*' --http1.1 --insecure --silent --output /dev/null --write-out '%{http_code}' --connect-timeout 1 --max-time 3 \
    --resolve "$known_host:$port:127.0.0.1" "https://$known_host:$port/" || true)
  [[ $known_status == 502 ]] && break
  sleep 0.2
done
[[ $known_status == 502 ]] || { echo "known Host did not reach upstream: $known_status" >&2; exit 1; }
# This log lives on the test container's private tmpfs. Count existing
# failures so that an earlier 444 cannot stand in for the next request.
probe_log=/var/log/nginx/subweb-http-failures.log
before=$(docker exec "$container_id" awk 'END {print NR}' "$probe_log")
unknown_host='unmatched.subweb-validation.invalid'
unknown_status=''
unknown_rc=0
unknown_status=$(curl -q --noproxy '*' --http1.1 --insecure --silent --output /dev/null --write-out '%{http_code}' --connect-timeout 1 --max-time 3 \
  --resolve "$known_host:$port:127.0.0.1" -H "Host: $unknown_host" "https://$known_host:$port/" ) || unknown_rc=$?
# A deliberate close can surface as an empty reply or a TLS read error.
# Accept either only with one new HTTPS 444 that never reached an upstream.
[[ ( $unknown_rc == 52 || $unknown_rc == 56 ) && $unknown_status == 000 ]] || { echo "unknown Host not rejected: $unknown_status/$unknown_rc" >&2; exit 1; }
docker exec "$container_id" cat "$probe_log" | awk -v before="$before" '
  END {
    ok = (NR == before + 1 && $2 == "scheme=https" && $3 == "route=other" &&
          $4 == "status=444" && $5 == "upstream_status=-")
    exit !ok
  }
' || { echo 'missing fresh nginx 444 without upstream for unknown Host' >&2; exit 1; }
printf 'nginx HTTPS Host behavior passed (listen=%s %s, known=%s, unknown=444 close, curl=%s HTTP=%s)\n' "$https_port" "$family" "$known_status" "$unknown_rc" "$unknown_status"
# Pad a valid, synthetic managed-link body with JSON whitespace. A 502 from
# the closed upstream proves forwarding. A local 413 must have no upstream.
probe_managed_body() {
  local size=$1 expected=$2 upstream=$3 rows status
  printf '%-*s' "$size" '{"query":"target=clash&url=https%3A%2F%2Fsource.invalid%2Fsub"}' > "$check_dir/managed.json"
  rows=$(docker exec "$container_id" awk 'END {print NR}' "$probe_log")
  status=$(curl -q --noproxy '*' --http1.1 --insecure --silent --show-error --output /dev/null --write-out '%{http_code}' \
    --connect-timeout 1 --max-time 5 --resolve "$known_host:$port:127.0.0.1" \
    -H 'Content-Type: application/json' -H 'Expect: 100-continue' --data-binary "@$check_dir/managed.json" \
    "https://$known_host:$port/managed-api/links")
  [[ $status == "$expected" ]] || { echo "managed body $size bytes: expected $expected, got $status" >&2; exit 1; }
  docker exec "$container_id" awk -v rows="$rows" -v status="$expected" -v upstream="$upstream" '
    END {
      ok = (NR == rows + 1 && $2 == "scheme=https" && $3 == "route=managed-api" &&
            $4 == "status=" status && $5 == "upstream_status=" upstream)
      exit !ok
    }
  ' "$probe_log" || { echo "missing fresh nginx evidence for managed body $size bytes" >&2; exit 1; }
}
probe_managed_body 114688 502 502
probe_managed_body 131072 502 502
probe_managed_body 131073 413 -
echo 'nginx managed POST body limits passed (112 KiB and 128 KiB forwarded, 128 KiB + 1 rejected locally)'
docker rm -f "$container_id" >/dev/null
container_id=''
# Verify the actual unit syntax with a temporary executable and docker unit,
# without changing the host's unit directories or starting systemd services.
mkdir "$check_dir/units"
cp deploy/systemd/*.service deploy/systemd/*.timer "$check_dir/units/"
printf '#!/bin/sh\nexit 0\n' > "$check_dir/subweb"
chmod 755 "$check_dir/subweb"
install_dir=$(sed -n 's/^WorkingDirectory=//p' deploy/systemd/subweb.service)
for service in "$check_dir"/units/*.service; do
  # Escape the literal installation directory for sed and replace only
  # the verified absolute path, using the temporary mock installation.
  escaped=$(printf '%s' "$install_dir" | sed 's/[\\.^$*[]/\\&/g')
  sed "s|$escaped|$check_dir|g" "$service" > "$service.tmp"
  mv "$service.tmp" "$service"
done
check_unit_paths "$check_dir/units"
printf '[Unit]\nDescription=Docker verification stub\n[Service]\nType=oneshot\nExecStart=/bin/true\n' > "$check_dir/units/docker.service"
# Resolve only the external targets needed by the templates and systemd's
# default dependencies. Loading the host's unit tree can import unrelated
# warnings from enabled services. Keep all diagnostics fatal in this tree.
for target in sysinit basic shutdown network-online multi-user timers; do
  printf '[Unit]\nDescription=Verification target %s\nDefaultDependencies=no\n' "$target" > "$check_dir/units/$target.target"
done
# Rewriting services through a temporary file applies the caller's umask.
# Set permissions after all copies and the verification stub are in place.
chmod 644 "$check_dir"/units/*.service "$check_dir"/units/*.timer "$check_dir"/units/*.target
systemd_output=$(SYSTEMD_UNIT_PATH="$check_dir/units" \
  systemd-analyze verify "$check_dir"/units/subweb.service "$check_dir"/units/subweb-backup.service \
    "$check_dir"/units/subweb-backup-verify.service "$check_dir"/units/subweb-backup.timer \
    "$check_dir"/units/subweb-backup-verify.timer 2>&1) || { printf '%s\n' "$systemd_output" >&2; exit 1; }
if [[ -n $systemd_output ]]; then printf '%s\n' "$systemd_output" >&2; exit 1; fi

bash scripts/verify-nginx-r50.sh

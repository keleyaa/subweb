#!/usr/bin/env bash
# Use synthetic credentials and traffic in one isolated Nginx container.
set -euo pipefail
cd "$(dirname "$0")/.."
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-nginx-r50.XXXXXXXX")
id=''
cleanup(){ if [[ -n $id ]]; then docker rm -f "$id" >/dev/null 2>&1 || true; fi; rm -rf -- "$work"; }
trap cleanup EXIT
for directive in 'keepalive_timeout 50s;' 'client_body_buffer_size 128k;' 'proxy_buffer_size 24k;' 'proxy_buffering on;' 'proxy_max_temp_file_size 0;' 'proxy_buffers 64 128k;' 'proxy_busy_buffers_size 256k;'; do
 grep -Fq "$directive" deploy/nginx/subweb.conf || { echo "missing $directive" >&2; exit 1; }
done
arch=$(docker info --format '{{.Architecture}}'); case $arch in aarch64) arch=arm64;; x86_64) arch=amd64;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/upstream" ./scripts/fixtures/r50-nginx
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=subweb-validation.invalid' -keyout "$work/key.pem" -out "$work/cert.pem" >/dev/null 2>&1
sed -E 's|^([[:space:]]*ssl_certificate[[:space:]]+).*;|\1/check/cert.pem;|;s|^([[:space:]]*ssl_certificate_key[[:space:]]+).*;|\1/check/key.pem;|' deploy/nginx/subweb.conf > "$work/cert-path.conf"
awk '/^upstream subweb_upstream[[:space:]]*\{/ {inside=1} inside && /^[[:space:]]*server[[:space:]]+/ {$0="    server 127.0.0.1:18080;"; n++} {print} inside && /^}/ {inside=0} END {if(n!=1)exit 1}' "$work/cert-path.conf" > "$work/subweb.conf"
listener=$(bash scripts/verify-deployment.sh --check-listener < "$work/subweb.conf")
read -r family https_port <<< "$listener"
if [[ $family == ipv6 ]]; then
 sed -E '/^[[:space:]]*listen[[:space:]]+\[::\]:[0-9]+[[:space:]].*ssl/ { s/[[:space:]]+ipv6only=(on|off)//g; s/;/ ipv6only=off;/; }' "$work/subweb.conf" > "$work/probe.conf"
 mv "$work/probe.conf" "$work/subweb.conf"
fi
printf 'events { worker_connections 64; }\nhttp { include /check/subweb.conf; }\n' > "$work/nginx.conf"
chmod 644 "$work"/*.pem "$work"/*.conf
id=$(docker run -d --rm --memory 1g --memory-swap 1g --cpus 1 --pids-limit 256 --read-only --security-opt no-new-privileges --tmpfs /var/cache/nginx --tmpfs /var/run --tmpfs /var/log/nginx -p "127.0.0.1::$https_port" -v "$work:/check:ro" --entrypoint /bin/sh "$image" -c '/check/upstream & exec nginx -c /check/nginx.conf -g "daemon off;"')
known_host=$(awk '/^map \$host \$subweb_https_origin[[:space:]]*\{/ {inside=1;next} inside && /^[[:space:]]*}/ {exit} inside && $1 !~ /^(#|default)/ && NF>=2 {print $1;exit}' deploy/nginx/subweb.conf)
[[ $known_host =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || exit 1
port=$(docker port "$id" "$https_port/tcp"); port=${port##*:}
for attempt in {1..40}; do status=$(curl -q --noproxy '*' -ksS --dump-header "$work/headers" --output /dev/null --write-out '%{http_code}' --max-time 2 --resolve "$known_host:$port:127.0.0.1" "https://$known_host:$port/r50/location" 2>/dev/null || true); [[ $status == 302 ]] && break; sleep 0.2; done
[[ $status == 302 ]] || { docker logs "$id"; exit 1; }
awk 'tolower($1)=="location:" {sub(/\r$/, ""); sub(/^[^:]+:[[:space:]]*/, ""); if(length($0)==8192)ok=1} END {exit !ok}' "$work/headers"
for size in 65536 114688; do
 printf '%*s' "$size" '' > "$work/post"
 result=$(curl -q --noproxy '*' -ksS --max-time 5 --resolve "$known_host:$port:127.0.0.1" --data-binary "@$work/post" "https://$known_host:$port/r50/post")
 [[ $result == "$size" ]] || exit 1
done
docker exec "$id" /check/upstream "$https_port" "$known_host"
[[ -z $(docker exec "$id" find /var/cache/nginx -type f 2>/dev/null) ]] || { echo 'request body reached a temporary file' >&2; exit 1; }
echo 'R50 Nginx passed 8192-byte Location, 64/112 KiB POST without body files and slow-client backend release'

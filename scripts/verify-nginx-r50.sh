#!/usr/bin/env bash
# Synthetic traffic and an Nginx-only upstream in one isolated container.
set -euo pipefail
cd "$(dirname "$0")/.."
runtime_only=false
if [[ ${1:-} == --runtime-only && $# == 1 ]]; then
 runtime_only=true # Used only by negative selftests to exercise the runtime probes.
elif [[ $# != 0 ]]; then
 echo 'usage: verify-nginx-r50.sh [--runtime-only]' >&2; exit 2
fi
image='nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2'
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-nginx-r51.XXXXXXXX")
chmod 755 "$work"
id=''
cleanup(){ if [[ -n $id ]]; then docker rm -f "$id" >/dev/null 2>&1 || true; fi; rm -rf -- "$work"; }
trap cleanup EXIT
bash scripts/verify-deployment.sh --nginx-directives < deploy/nginx/subweb.conf > "$work/directives.conf"
if ! $runtime_only; then
 awk '{$1=$1;print}' "$work/directives.conf" > "$work/normalized.conf"
 for directive in 'keepalive_timeout 50s;' 'client_body_buffer_size 128k;' 'proxy_buffer_size 24k;' 'proxy_buffering on;' 'proxy_max_temp_file_size 0;' 'proxy_buffers 64 128k;' 'proxy_busy_buffers_size 256k;'; do
  grep -Fxq "$directive" "$work/normalized.conf" || { echo "missing $directive" >&2; exit 1; }
 done
fi
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=subweb-validation.invalid' -keyout "$work/key.pem" -out "$work/cert.pem" >/dev/null 2>&1
sed -E 's|^([[:space:]]*ssl_certificate[[:space:]]+).*;|\1/check/cert.pem;|;s|^([[:space:]]*ssl_certificate_key[[:space:]]+).*;|\1/check/key.pem;|;s|(error_log[^;]*) crit;|\1 warn;|; /^[[:space:]]*listen[[:space:]].*[[:space:]]ssl([[:space:]]|;)/s/;/ sndbuf=16k;/' "$work/directives.conf" > "$work/cert-path.conf"
awk '/^upstream subweb_upstream[[:space:]]*\{/ {inside=1} inside && /^[[:space:]]*server[[:space:]]+/ {$0="    server 127.0.0.1:18080;"; n++} {print} inside && /^}/ {inside=0} END {if(n!=1)exit 1}' "$work/cert-path.conf" > "$work/subweb.conf"
listener=$(bash scripts/verify-deployment.sh --check-listener < "$work/subweb.conf")
read -r family https_port <<< "$listener"
if [[ $family == ipv6 ]]; then
 sed -E '/listen[[:space:]]+\[::\]:[0-9]+[[:space:]].*ssl/ { s/[[:space:]]+ipv6only=(on|off)//g; s/;/ ipv6only=off;/; }' "$work/subweb.conf" > "$work/probe.conf"
 mv "$work/probe.conf" "$work/subweb.conf"
fi
location='https://example.invalid/'
location+=$(printf '%*s' "$((8192-${#location}))" '' | tr ' ' a)
dd if=/dev/zero of="$work/2m.bin" bs=1048576 count=2 2>/dev/null
cat > "$work/nginx.conf" <<EOF
user root;
worker_processes 1;
error_log /var/log/nginx/probe-error.log warn;
events { worker_connections 128; }
http {
 client_body_temp_path /var/cache/nginx/client_temp;
 proxy_temp_path /var/cache/nginx/proxy_temp;
 log_format probe '\$uri \$request_time \$body_bytes_sent';
 include /check/subweb.conf;
 server {
  listen 127.0.0.1:18080 sndbuf=16k;
  client_body_buffer_size 256k;
  client_max_body_size 256k;
  access_log /var/log/nginx/upstream.log probe;
  set \$redirect_a "${location:0:2048}";
  set \$redirect_b "${location:2048:2048}";
  set \$redirect_c "${location:4096:2048}";
  set \$redirect_d "${location:6144:2048}";
  location = /r50/location { return 302 "\$redirect_a\$redirect_b\$redirect_c\$redirect_d"; }
  location = /r50/post { return 200 "accepted"; }
  location = /r50/slow { alias /check/2m.bin; sendfile off; output_buffers 1 16k; }
 }
}
EOF
chmod 644 "$work"/*.pem "$work"/*.conf "$work/2m.bin"
# Bound the loopback receive window before either TCP handshake. Otherwise
# autotuning can absorb the whole response even with proxy buffering disabled.
# Root-owned readonly tmpfs directories avoid ownership repair against a
# non-root host bind. The root master retains only NET_BIND_SERVICE.
id=$(docker run -d --pull never --memory 1g --memory-swap 1g --cpus 1 --pids-limit 256 --read-only --cap-drop ALL --cap-add NET_BIND_SERVICE --security-opt no-new-privileges --sysctl 'net.ipv4.tcp_rmem=4096 16384 65536' --sysctl 'net.ipv4.ip_unprivileged_port_start=1024' --tmpfs /var/cache/nginx:mode=1777 --tmpfs /var/run:mode=1777 --tmpfs /var/log/nginx:mode=1777 -p "127.0.0.1::$https_port" -v "$work:/check:ro" --tmpfs /var/cache/nginx/client_temp:ro,size=64k,mode=0755,uid=0,gid=0 --tmpfs /var/cache/nginx/proxy_temp:ro,size=64k,mode=0755,uid=0,gid=0 --entrypoint nginx "$image" -c /check/nginx.conf -g 'daemon off;')
known_host=$(awk '/^map \$host \$subweb_https_origin[[:space:]]*\{/ {inside=1;next} inside && /^[[:space:]]*}/ {exit} inside && $1 !~ /^(#|default)/ && NF>=2 {print $1;exit}' "$work/directives.conf")
[[ $known_host =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || exit 1
port=$(docker port "$id" "$https_port/tcp") || { docker logs "$id"; exit 1; }; port=${port##*:}
probe=(curl -q --noproxy '*' -ksS --http1.1 --resolve "$known_host:$port:127.0.0.1")
for attempt in {1..40}; do
 status=$("${probe[@]}" --dump-header "$work/headers" --output /dev/null --write-out '%{http_code}' --max-time 2 "https://$known_host:$port/r50/location" 2>/dev/null || true)
 [[ $status == 302 ]] && break
 sleep 0.2
done
[[ $status == 302 ]] || { docker logs "$id"; echo 'Location probe failed' >&2; exit 1; }
awk 'tolower($1)=="location:" {sub(/\r$/, ""); sub(/^[^:]+:[[:space:]]*/, ""); if(length($0)==8192)ok=1} END {exit !ok}' "$work/headers"
for size in 65536 114688; do
 printf '%*s' "$size" '' > "$work/post"
 status=$("${probe[@]}" --max-time 5 --output "$work/result" --write-out '%{http_code}' --data-binary "@$work/post" "https://$known_host:$port/r50/post")
 [[ $status == 200 && $(cat "$work/result") == accepted ]] || { echo "POST probe failed ($size bytes, HTTP $status)" >&2; exit 1; }
done
# Keep the slow receiver in the namespace whose TCP window is bounded above.
# The host-side Docker port forward may buffer a complete response by itself.
stats=$(docker exec "$id" curl -q --noproxy '*' -ksS --http1.1 \
 --resolve "$known_host:$https_port:127.0.0.1" --max-time 15 --limit-rate 512k \
 --output /var/run/received --write-out '%{http_code} %{size_download} %{time_total}' \
 "https://$known_host:$https_port/r50/slow")
awk '$1==200 && $2==2097152 && $3>=2 {ok=1} END {exit !ok}' <<< "$stats" || { echo "incomplete slow-client response $stats" >&2; exit 1; }
(( $(docker exec "$id" sh -c 'wc -c < /var/run/received') == 2097152 )) || exit 1
docker exec "$id" cat /var/log/nginx/upstream.log > "$work/upstream.log"
awk '$1=="/r50/slow" && $2<1 && $3==2097152 {ok=1} END {exit !ok}' "$work/upstream.log" || { echo 'upstream was held by slow client' >&2; cat "$work/upstream.log" >&2; exit 1; }
docker exec "$id" sh -c 'cat /var/log/nginx/*error.log' > "$work/errors"
if grep -Ei 'buffered to a temporary file|read-only file system|permission denied' "$work/errors"; then echo 'temporary file access attempted' >&2; exit 1; fi
echo "R51 Nginx passed 8192-byte Location, 64/112 KiB POST, read-only temp directories, slow client $stats"
cat "$work/upstream.log"

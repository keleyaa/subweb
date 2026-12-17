# R42 断网内核复验

在含 R42 修改和测试的干净源码副本运行。使用 Bash、macOS 的 `sandbox-exec` 和本地缓存的 Go 模块。用环境变量 `M`、`S`、`GEO` 分别指向本机 Mihomo、sing-box 和 Country.mmdb 的绝对路径。所有样本均由仓库内的合成夹具生成，配置编号冲突时导出会失败。检查只加载配置，不启动代理或连接节点。Stash 和 ClashR 只使用 Mihomo 校验语法。

R35～R41 共 997 份，Mihomo v1.19.32 通过 729 份，sing-box v1.14.9 通过 268 份。R42 新增 343 份，其中 69 份源和 274 份产物，Mihomo 通过 251 份，sing-box 通过 92 份。另有 87 份边界探针，单独检查预期退出码，不计入正向总数。

## 导出与复验

```bash
(
set -euo pipefail
umask 077
unset ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS
test -x "$M"
test -x "$S"
test -r "$GEO"
q=$(mktemp -d "${TMPDIR:-/tmp}/subweb-kernels.XXXXXXXX")
mkdir "$q/home"
cp "$GEO" "$q/home/Country.mmdb"
sandbox=(/usr/bin/sandbox-exec -p '(version 1)(allow default)(deny network*)')
"${sandbox[@]}" "$M" -v | grep -F 'v1.19.32'
version=$("${sandbox[@]}" "$S" version)
grep -F 'version 1.14.9' <<< "$version"
for tag in with_quic with_wireguard with_utls with_clash_api with_gvisor; do
  grep -Fq "$tag" <<< "$version"
done
for n in 35 36 37 38 39 40 41 42; do
  export "SUBWEB_R${n}_DUMP=$q/r$n"
done
export SUBWEB_R42_PROBES="$q/probes"
GOPROXY=off go test -count=1 -run '^TestKernelConfigsR3[5678]$|^TestR39|^TestR40|^TestR4[12]' ./internal/engine
(
cd "$q/home"
export HOME="$PWD"
for n in 35 36 37 38 39 40 41 42; do
  m=0
  s=0
  for cfg in "$q/r$n"/*; do
    case "$cfg" in
      *.diag) continue ;;
      *.singbox)
        "${sandbox[@]}" "$S" check -c "$cfg" > "$cfg.log" 2>&1 || { cat "$cfg.log"; exit 1; }
        s=$((s+1)) ;;
      *.clash|*.clashr|*.stash)
        "${sandbox[@]}" "$M" -d "$HOME" -t -f "$cfg" > "$cfg.log" 2>&1 || { cat "$cfg.log"; exit 1; }
        grep -Fq 'test is successful' "$cfg.log"
        m=$((m+1)) ;;
      *) echo "unexpected sample $cfg" >&2; exit 1 ;;
    esac
    test -s "$cfg.diag"
  done
  echo "R$n Mihomo=$m sing-box=$s"
  case "$n/$m/$s" in
    35/64/30|36/135/35|37/167/37|38/9/10|39/45/22|40/172/61|41/137/73|42/251/92) ;;
    *) echo 'unexpected sample count' >&2; exit 1 ;;
  esac
done
invalid=0
platform=0
legacy=0
for cfg in "$q/probes"/*; do
  case "$cfg" in
    *.diag) continue ;;
    *.singbox) check=("$S" check -c "$cfg") ;;
    *.clash) check=("$M" -d "$HOME" -t -f "$cfg") ;;
    *) exit 1 ;;
  esac
  test -s "$cfg.diag"
  rc=0
  "${sandbox[@]}" "${check[@]}" > "$cfg.log" 2>&1 || rc=$?
  case "$(basename "$cfg")" in
    02-int-*|02-mark-*|06-mark-[67]*)
      test "$rc" = 1
      grep -Fq 'only supported on Linux' "$cfg.log"
      platform=$((platform+1)) ;;
    02-v[46]-*|02-only[46]-*|08-strategy-*)
      case "$cfg" in
        */08-strategy-3-input.singbox) test "$rc" = 0 ;;
        *) test "$rc" = 1; grep -Fq 'ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS' "$cfg.log" ;;
      esac
      ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS=true \
        "${sandbox[@]}" "${check[@]}" > "$cfg.compat.log" 2>&1
      legacy=$((legacy+1)) ;;
    *)
      test "$rc" = 1
      case "$cfg" in
        *.singbox) grep -q 'FATAL' "$cfg.log" ;;
        *.clash) grep -Fq 'test failed' "$cfg.log" ;;
      esac
      invalid=$((invalid+1)) ;;
  esac
done
echo "invalid=$invalid Linux=$platform legacy=$legacy"
test "$invalid/$platform/$legacy" = 67/8/12
)
printf 'Samples and logs in %s\n' "$q"
)
```

每次应使用新目录。67 份不合法源均被对应内核拒绝。另 8 份非零 `routing_mark` 在 macOS 上受平台限制，见下方 Linux 校验。12 份旧 `domain_strategy` 源中 11 份默认被拒，1 份自带更高优先级的显式解析策略，默认通过。仅对这 12 份源单独开启旧选项兼容开关，12 份都通过。所有正向样本和转换产物始终使用默认环境。

## Linux 路由标记复验

将 `Q` 设为上一步打印的临时目录，`LINUX_S` 指向与 Docker 原生架构匹配、可执行的 Linux sing-box v1.14.9 静态二进制。使用本机 Docker 的 Unix 套接字及已缓存的 Debian 镜像，不发布端口。此步骤只检查配置，与 systemd 真机验收无关。

```bash
(
set -euo pipefail
test -x "$LINUX_S"
test -d "$Q/probes"
case "${DOCKER_HOST:-unix:///}" in unix:///*) ;; *) exit 1 ;; esac
ctx=$(docker context show)
case "$(docker context inspect "$ctx" -f '{{.Endpoints.docker.Host}}')" in unix:///*) ;; *) exit 1 ;; esac
docker --context "$ctx" run --rm --pull never --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --user "$(id -u):$(id -g)" \
  -v "$LINUX_S:/sing-box:ro" -v "$Q/probes:/inputs:ro" \
  debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e \
  sh -ec '
    /sing-box version | grep -F "version 1.14.9"
    /sing-box version | grep -F with_gvisor
    n=0
    for f in /inputs/02-mark-*.singbox /inputs/02-int-*.singbox /inputs/06-mark-[67]*.singbox; do
      /sing-box check -c "$f"
      n=$((n+1))
    done
    test "$n" = 8
    echo "Linux routing_mark passed: $n"
  '
)
```

本轮在 linux/arm64 上通过 8 份，包括 R42-02 的 4 份输入和 R42-06 的两组输入及产物。

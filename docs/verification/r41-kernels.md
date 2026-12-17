# R41 断网内核重放

在含本轮源码与测试的干净副本根目录运行。准备好 Go 模块、本机 `verge-mihomo` v1.19.32、sing-box v1.14.9 和本地 `Country.mmdb`，把三个文件的绝对路径依次放入环境变量 `M`、`S`、`GEO`。sing-box 需要 `with_quic,with_wireguard,with_utls,with_clash_api,with_gvisor`。以下 Bash 命令使用 macOS 的 `sandbox-exec`，仅做配置加载检查，不启动代理。诊断与配置留在新建的私有目录。

```bash
(
set -euo pipefail
umask 077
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
for n in 35 36 37 38 39 40 41; do
  export "SUBWEB_R${n}_DUMP=$q/r$n"
done
GOPROXY=off go test -count=1 -run '^TestKernelConfigsR3[5678]$|^TestR39|^TestR40|^TestR41' ./internal/engine
cd "$q/home"
export HOME="$PWD"
for n in 35 36 37 38 39 40 41; do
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
    35/64/30|36/135/35|37/167/37|38/9/10|39/45/22|40/172/61|41/137/73) ;;
    *) echo 'unexpected sample count' >&2; exit 1 ;;
  esac
done
printf 'Samples and logs in %s\n' "$q"
)
```

| 范围 | Clash | Stash | ClashR | sing-box | 通过 |
|---|---:|---:|---:|---:|---:|
| R35～R40 | 341 | 197 | 54 | 195 | 787/787 |
| R41 | 84 | 53 | 0 | 73 | 210/210 |

R41 包含 55 份有效源配置和 155 份转换产物。R41-01～09 各有 8、36、36、16、22、54、4、24、10 份。无效源的反例独立验证，不计入应通过的样本。Mihomo 只给 Stash 和 ClashR 提供语法参照。上述数字不表示已连接实际节点或在原生客户端验证。

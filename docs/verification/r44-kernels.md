# R44 断网内核复验

基线为 `3ded038` 加第 44 轮补丁。Go 测试在空目录中独占创建每个样本及同名 `.diag`，重名即失败。输入均为合成数据。计数表只包含断网配置检查，回环行为检查单列。Mihomo 只为 Stash 和 ClashR 提供语法参照，未验证这两个原生客户端。文本、URI 及预期在转换阶段失败的请求由 Go 断言检查，不计入正向内核份数。

## 历史重放

先按 [R42 复验步骤](r42-kernels.md) 的两个 Bash 块依次运行 R35～R42，第二段要传入第一段的 `Q` 与对应 Linux 版 `LINUX_S`，并预取指定摘要的 Debian 镜像。再运行 [R43 的新增样本](r43-kernels.md#r43-新增样本) 一次。macOS 与 Linux 的 sing-box 版本均为 1.14.9，启用 `with_quic,with_wireguard,with_utls,with_clash_api,with_gvisor`。

| 轮次 | Mihomo 1.19.32 | sing-box 1.14.9 | 正向 | 另计探针 |
|---|---:|---:|---:|---:|
| R35～R42 | 980 | 360 | 1,340 | 87 |
| R43 | 268 | 58 | 326 | 47 |
| 历史合计 | 1,248 | 418 | 1,666 | 134 |
| R44 | 340 | 76 | 416 | 32 |
| 总计 | 1,588 | 494 | 2,082 | 166 |

正向全部退出 0。前 87 个探针包含 67 个预期拒绝、8 个 macOS 不支持而 Linux 通过的 `routing_mark` 配置、12 个旧选项默认与兼容模式对照。R43 的 47 份探针均按预期退出 1，包括两份依赖特定地理数据的自定义站点配置。

## R44 新增样本

在源码根目录的 macOS Bash 中运行，使用本机 Go 模块缓存和 Python 3。将 `M`、`S` 及 `GEO` 设置为 verge-mihomo、sing-box、Country.mmdb 的绝对路径，在 Country.mmdb 同目录提供 `geoip.dat` 与 `geosite.dat`。命令校验内核版本、编译标签、逐项计数、诊断文件、退出码和拒绝原因，最后打印独立目录，保留逐份日志及 SHA-256 清单。

```bash
(
set -euo pipefail
umask 077
unset ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER
test -x "$M" && test -x "$S"
q=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r44.XXXXXXXX")
mkdir "$q/home"
cp "$GEO" "$q/home/Country.mmdb"
cp "$(dirname "$GEO")/geoip.dat" "$q/home/GeoIP.dat"
cp "$(dirname "$GEO")/geosite.dat" "$q/home/GeoSite.dat"
sandbox=(/usr/bin/sandbox-exec -p '(version 1)(allow default)(deny network*)')
"${sandbox[@]}" "$M" -v | grep -F 'v1.19.32'
version=$("${sandbox[@]}" "$S" version)
grep -F 'version 1.14.9' <<< "$version"
for tag in with_quic with_wireguard with_utls with_clash_api with_gvisor; do
  grep -Fq "$tag" <<< "$version"
done
export SUBWEB_R44_DUMP="$q/r44" SUBWEB_R44_PROBES="$q/probes"
GOPROXY=off go test -count=1 -run '^TestR44' ./internal/engine
cd "$q/home"
export HOME="$PWD"
python3 -I - <<'PY'
import collections, hashlib, json, os, subprocess
from pathlib import Path

sandbox = ['/usr/bin/sandbox-exec', '-p', '(version 1)(allow default)(deny network*)']
expected = {
    'r44': {'01':30, '02':40, '03':16, '04':20, '05':80, '06':24,
            '07':20, '08':44, '09':102, '15':15, '16':25},
    'probes': {'06':2, '07':1, '08':4, '09':24, '16':1},
}
errors = {
    '06': ('duplicate name',),
    '07': ('unsupported RCode type',),
    '08': ('invalid action', 'domain is empty'),
    '09': ('country code could not be empty', 'empty listname'),
    '16': ('unsupport proxy type',),
}
for group, key in [('r44', 'SUBWEB_R44_DUMP'), ('probes', 'SUBWEB_R44_PROBES')]:
    folder = Path(os.environ[key])
    samples = sorted(p for p in folder.iterdir() if p.suffix in ('.clash', '.stash', '.clashr', '.singbox'))
    assert collections.Counter(p.name[:2] for p in samples) == expected[group]
    assert len(samples) == len(list(folder.glob('*.diag')))
    counts = collections.Counter(p.suffix for p in samples)
    if group == 'r44':
        assert counts == {'.clash':207, '.stash':132, '.clashr':1, '.singbox':76}
        assert sum('-input.' in p.name for p in samples) == 103
    else:
        assert counts == {'.clash':32} and all('-input.' in p.name for p in samples)
    with (folder.parent / (group+'.sha256')).open('x') as manifest:
        for p in samples:
            json.loads(Path(str(p)+'.diag').read_text())
            sb = p.suffix == '.singbox'
            cmd = [os.environ['S'], 'check', '-c', str(p)] if sb else [
                os.environ['M'], '-d', os.environ['HOME'], '-t', '-f', str(p)]
            result = subprocess.run(sandbox+cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=20)
            msg = result.stdout.decode(errors='replace')
            with Path(str(p)+'.log').open('xb') as log:
                log.write(result.stdout)
            if group == 'r44':
                ok = result.returncode == 0 and (sb or 'test is successful' in msg)
            else:
                reasons = errors[p.name[:2]]
                ok = result.returncode == 1 and any(reason in msg for reason in reasons)
            if not ok:
                raise SystemExit(f'{p.name} rc={result.returncode} {msg[-500:]}')
            print(hashlib.sha256(p.read_bytes()).hexdigest(), ' '+group+'/'+p.name, file=manifest)
    print(group, len(samples), 'Mihomo', len(samples)-counts['.singbox'], 'sing-box', counts['.singbox'])
PY
printf 'Samples and logs in %s\n' "$q"
)
```

实测命令整体退出 0，计数如下。

```text
r44 416 Mihomo 340 sing-box 76
probes 32 Mihomo 32 sing-box 0
```

正向含 103 份输入和 313 份产物。R44-16 在 14 个目标上分别检查完整配置、仅节点、客户端直连与规则集模式。还检查多源同名控制出站、256 与 257 个解析器、113 个不同节点告警的顺序和省略数量，以及 SNI、ECH、文本字段处理。257 项是转换器上限的负例，源配置本身可通过 Mihomo。32 份非法源因重名、未知响应码、启用中的空过滤条目、站点空名、无效节点类型而被拒绝。

补充回环验证从 `01-{node,single,many,test}-false.{clash,stash}` 的八份产物提取 DNS 段，增加随机本机监听端口，在仅允许回环的沙箱内运行 Mihomo。对每份配置发送一条 `probe.example.test` 的 TXT 查询，均收到 `REFUSED`，响应码 5，答案数 0。这只验证指定的 DNS 请求路径。Mihomo v1.19.32 在 `dns/util.go` 的 system 分支调用 `newSystemClient()`，不传递 `ProxyName`，仅靠 `-t` 无法确认系统解析使用了指定出站。

同样提取 `07-*.{clash,stash}` 的六类合法 DNS 段，向 `a.example` 各发一条 TXT 查询。Mihomo 处理这 12 条策略查询时，`success`、`format_error`、`server_failure`、`name_error`、`not_implemented`、`refused` 依次返回响应码 0～5，均无答案记录。

## R45 补充覆盖

R44 的独立计数仍为 416 份正向和 32 份探针。[R45 复验](r45-kernels.md) 另增 270 份正向和 9 份探针，其中包括两个来源顺序下的 Clash、Stash 多源产物。`quan` 的字段由解码往返检查。R35～R45 合计 2,352 份正向和 175 份探针。

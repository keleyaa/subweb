# R45 断网内核复验

基线为 `9620781` 叠加第 45 轮修复。在干净源码副本中使用合成数据，不下载订阅或连接节点。Stash、ClashR 仅以 Mihomo 作为语法参照。分享链接和文本格式使用 Go 往返或错误断言，不计入内核配置数。

## 历史和本轮计数

先按 [R42 的两个 Bash 块](r42-kernels.md) 完成 R35～R42，再依次执行 [R43](r43-kernels.md#r43-新增样本)、[R44](r44-kernels.md#r44-新增样本) 与下方的新增样本。各轮只计一次。历史样本来自当前代码重新导出，配置内容可以随修复变更。

| 轮次 | Mihomo 1.19.32 | sing-box 1.14.9 | 正向合计 | 另计探针 |
|---|---:|---:|---:|---:|
| R35～R42 | 980 | 360 | 1,340 | 87 |
| R43 | 268 | 58 | 326 | 47 |
| R44 | 340 | 76 | 416 | 32 |
| 历史小计 | 1,588 | 494 | 2,082 | 166 |
| R45 | 244 | 26 | 270 | 9 |
| 总计 | 1,832 | 520 | 2,352 | 175 |

正向样本全部退出 0。历史探针包括 146 个预期拒绝、8 个只在 Linux 通过的 `routing_mark` 配置及 12 个旧选项默认与兼容模式对照。新探针全部由 Mihomo 拒绝，逐条核对出错字段或响应码。Linux 对照容器没有启动 systemd。

## R45 新增样本

在 macOS 的 Bash 中运行，工作目录为源码根目录。`M`、`S`、`GEO` 分别为 verge-mihomo、sing-box 和 Country.mmdb 的绝对路径。地理数据目录还需包含 `geoip.dat`、`geosite.dat`。使用缓存的 Go 依赖和 Python 3。每个样本和诊断文件都以独占模式写入。配置检查在断网沙箱内执行。

```bash
(
set -euo pipefail
umask 077
unset ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER
test -x "$M" && test -x "$S"
q=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r45.XXXXXXXX")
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
export SUBWEB_R45_DUMP="$q/r45" SUBWEB_R45_PROBES="$q/probes"
GOPROXY=off go test -count=1 -run '^TestR45' ./internal/engine
cd "$q/home"
export HOME="$PWD"
python3 -I - <<'PY'
import collections, hashlib, json, os, subprocess
from pathlib import Path

sandbox = ['/usr/bin/sandbox-exec', '-p', '(version 1)(allow default)(deny network*)']
expected = {
    'r45': {'01':76, '02':28, '03':20, '04':47, '05':62, '06':24, '10':13},
    'probes': {'04':5, '05':4},
}
errors = {
    '04': ('ip-version', 'routing-mark', 'tfo', 'mptcp', 'interface-name'),
    '05': ('unsupported RCode type: wrong', 'unsupported RCode type: REFUSED',
           'unsupported RCode type: refused:123', 'default nameserver should be pure IP'),
}
for group, key in [('r45', 'SUBWEB_R45_DUMP'), ('probes', 'SUBWEB_R45_PROBES')]:
    folder = Path(os.environ[key])
    samples = sorted(p for p in folder.iterdir() if p.suffix in ('.clash', '.stash', '.clashr', '.singbox'))
    assert collections.Counter(p.name[:2] for p in samples) == expected[group]
    if group == 'probes':
        assert {p.name for p in samples} == {
            f'{task}-invalid-{i}-input.clash' for task, labels in errors.items() for i in range(len(labels))}
    assert len(samples) == len(list(folder.glob('*.diag')))
    counts = collections.Counter(p.suffix for p in samples)
    if group == 'r45':
        assert counts == {'.clash':158, '.stash':86, '.singbox':26}
        assert sum('-input.' in p.name for p in samples) == 81
    else:
        assert counts == {'.clash':9} and all('-input.' in p.name for p in samples)
    with (folder.parent / (group+'.sha256')).open('x') as manifest:
        for p in samples:
            diag = Path(str(p)+'.diag')
            json.loads(diag.read_text())
            sb = p.suffix == '.singbox'
            cmd = [os.environ['S'], 'check', '-c', str(p)] if sb else [
                os.environ['M'], '-d', os.environ['HOME'], '-t', '-f', str(p)]
            result = subprocess.run(sandbox+cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=20)
            msg = result.stdout.decode(errors='replace')
            with Path(str(p)+'.log').open('xb') as log:
                log.write(result.stdout)
            if group == 'r45':
                ok = result.returncode == 0 and (sb or 'test is successful' in msg)
            else:
                reason = errors[p.name[:2]][int(p.name.split("-")[2])]
                ok = result.returncode == 1 and reason in msg
            if not ok:
                raise SystemExit(f'{p.name} rc={result.returncode} {msg[-500:]}')
            for item in (p, diag):
                print(hashlib.sha256(item.read_bytes()).hexdigest(), ' '+group+'/'+item.name, file=manifest)
    print(group, len(samples), 'Mihomo', len(samples)-counts['.singbox'], 'sing-box', counts['.singbox'])
PY
printf 'Samples and logs in %s\n' "$q"
)
```

实测退出 0。正向样本中有 81 份输入和 189 份产物，Clash 158 份、Stash 86 份、sing-box 26 份。

```text
r45 270 Mihomo 244 sing-box 26
probes 9 Mihomo 9 sing-box 0
```

| 任务 | 正向 | 探针 | 主要断言 |
|---|---:|---:|---|
| R45-01 | 76 | 0 | DNS 组的实际成员、默认项、静态展开、名称与类型排除、提供方告警、嵌套组、UDP 与改名往返 |
| R45-02 | 28 | 0 | 内建成员顺序、默认项、拒绝与直连映射，不能等价转换时严格拒绝 |
| R45-03 | 20 | 0 | selector 与 urltest 选项、默认项和跨内核限制 |
| R45-04 | 47 | 5 | 直连出站弱类型解码，错误字段的过滤、点名和严格拒绝 |
| R45-05 | 62 | 4 | 响应码 URL 的协议大小写、路径、查询、片段与引导池限制 |
| R45-06 | 24 | 0 | 系统解析器默认直连，无效的代理绕行改为拒绝 |
| R45-10 | 13 | 0 | 多源正反顺序、同名控制出站、本来源内展开，另含 quan 的两份 YAML 输入 |

`TestR44MultiSource` 的两份 sing-box 产物仍由 R44 导出。`TestR45MultiSource` 补充 Clash 和 Stash 各两份，另测两种顺序下的 `include-all`。`TestR45QuanFields` 对完整和仅节点两种请求解码 Base64 分享链接，逐项核对 VMess 的 SNI、WebSocket 路径和 Host，核对 Shadowsocks 的特殊字符及过滤原因。`quan` 与 `quanx` 的格式不同。

## 回环行为补充

在仅允许回环的沙箱中，从 22 份合成源及 44 份 Clash、Stash 产物提取 `sel` 和本地声明的成员，关闭代理监听，不加载其他规则或探测组。使用随机回环控制端口读取 Mihomo 的 `/proxies/sel`。按服务器名对齐改名成员，按首次出现顺序对齐同名条目。默认选中项、不同成员顺序、隐藏状态和 UDP 能力均一致。显式成员同时被 `include-all` 展开时，源列表可重复出现同一个名称，产物只保留一次。

另从 `05-0-true` 到 `05-8-true` 的 Clash、Stash 产物提取 DNS 段，临时增加本机回环监听。对 `a.example` 的 18 次 TXT 查询均按指定码返回，响应码覆盖 0～5，答案数均为 0。以上仅验证列出的合成路径，不代表外部节点可达、原生客户端兼容或已完成独立 Linux 主机验收。

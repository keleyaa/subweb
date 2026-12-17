# R46 断网内核复验

基线为 `0005a93` 叠加第 46 轮修复。所有配置来自本轮代码导出的合成夹具，不下载订阅，不连接节点。Stash 和 ClashR 只用 Mihomo 检查语法。分享链接和文本格式使用 Go 往返或错误断言，不计入内核配置数。

## 历史和本轮计数

按 [R42 的两个 Bash 块](r42-kernels.md) 完成 R35～R42，再依次执行 [R43](r43-kernels.md#r43-新增样本)、[R44](r44-kernels.md#r44-新增样本)、[R45](r45-kernels.md#r45-新增样本) 和下方新增样本。历史样本使用当前代码重新导出，内容可随修复改变。每份配置只计一次，诊断文件和重复复验不另计数。

| 轮次 | Mihomo 1.19.32 | sing-box 1.14.9 | 正向合计 | 另计探针 |
|---|---:|---:|---:|---:|
| R35～R42 | 980 | 360 | 1,340 | 87 |
| R43 | 268 | 58 | 326 | 47 |
| R44 | 340 | 76 | 416 | 32 |
| R45 | 244 | 26 | 270 | 9 |
| 历史小计 | 1,832 | 520 | 2,352 | 175 |
| R46 | 344 | 81 | 425 | 6 |
| 总计 | 2,176 | 601 | 2,777 | 181 |

历史探针中 155 份按预期拒绝，8 份 `routing_mark` 在 macOS 拒绝、Linux 接受，12 份核对旧选项的默认和兼容模式。新增 6 份均按预期拒绝，逐份检查退出码和原因。Linux 对照容器没有启动 systemd。

## R46 新增样本

从干净源码副本根目录用 macOS Bash 执行。`M`、`S`、`GEO` 分别是 verge-mihomo、带 gVisor 的 sing-box 和 Country.mmdb 的绝对路径，地理数据目录还要有 `geoip.dat` 和 `geosite.dat`。使用本机已缓存的 Go 依赖和 Python 3。在单独的临时目录中独占写入样本、诊断、校验和及日志。

```bash
(
set -euo pipefail
umask 077
unset ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER
test -x "$M" && test -x "$S"
q=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r46.XXXXXXXX")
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
export SUBWEB_R46_DUMP="$q/r46" SUBWEB_R46_PROBES="$q/probes"
GOPROXY=off go test -count=1 -run '^TestR46' ./internal/engine ./internal/engine/renderer ./internal/ctl
cd "$q/home"
export HOME="$PWD"
python3 -I - <<'PY'
import collections, hashlib, json, os, subprocess
from pathlib import Path

if not __debug__:
    raise SystemExit('Python assertions must be enabled')
sandbox = ['/usr/bin/sandbox-exec', '-p', '(version 1)(allow default)(deny network*)']
expected = {
    'r46': {'01':65, '02':24, '03':48, '04':28, '05':88, '06':56, '07':36, '08':33, '10':47},
    'probes': {'06':3, '08':3},
}
errors = {
    '06-invalid-0-input.clash': ("'dialer-proxy' expected type 'string'", "'bool'"),
    '06-invalid-1-input.clash': ("'dialer-proxy' expected type 'string'", "'[]interface {}'"),
    '06-invalid-2-input.clash': ("'dialer-proxy' expected type 'string'", "'map[string]interface {}'"),
    '08-empty-tfo-input.clash': ("'tfo' expected type 'bool'", "'string'"),
    '08-empty-mptcp-input.clash': ("'mptcp' expected type 'bool'", "'string'"),
    '08-empty-routing-mark-input.clash': ("cannot parse 'routing-mark' as int", r'parsing \"\": invalid syntax'),
}
for group, key in [('r46', 'SUBWEB_R46_DUMP'), ('probes', 'SUBWEB_R46_PROBES')]:
    folder = Path(os.environ[key])
    samples = sorted(p for p in folder.iterdir() if p.suffix in ('.clash', '.stash', '.clashr', '.singbox'))
    assert collections.Counter(p.name[:2] for p in samples) == expected[group]
    if group == 'probes':
        assert {p.name for p in samples} == errors.keys()
    assert len(samples) == len(list(folder.glob('*.diag')))
    counts = collections.Counter(p.suffix for p in samples)
    if group == 'r46':
        assert counts == {'.clash':243, '.stash':96, '.clashr':5, '.singbox':81}
        assert sum('-input.' in p.name for p in samples) == 135
    else:
        assert counts == {'.clash':6} and all('-input.' in p.name for p in samples)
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
            if group == 'r46':
                ok = result.returncode == 0 and (sb or 'test is successful' in msg)
            else:
                ok = result.returncode == 1 and all(reason in msg for reason in errors[p.name])
            if not ok:
                raise SystemExit(f'{p.name} rc={result.returncode} {msg[-500:]}')
            for item in (p, diag):
                print(hashlib.sha256(item.read_bytes()).hexdigest(), ' '+group+'/'+item.name, file=manifest)
    print(group, len(samples), 'Mihomo', len(samples)-counts['.singbox'], 'sing-box', counts['.singbox'])
PY
printf 'Samples and logs in %s\n' "$q"
)
```

正向样本退出码均为 0。135 份输入和 290 份产物合计包括 Clash 243 份、Stash 96 份、ClashR 5 份、sing-box 81 份。

```text
r46 425 Mihomo 344 sing-box 81
probes 6 Mihomo 6 sing-box 0
```

| 任务 | 正向 | 探针 | 主要断言 |
|---|---:|---:|---|
| R46-01 | 65 | 0 | 10 种适配器的 UDP 省略值、显式开关、请求覆盖、复用与跨目标降级 |
| R46-02 | 24 | 0 | 自动测速的可映射选项、逐字段告警与严格拒绝 |
| R46-03 | 48 | 0 | 三种自动组、单成员、探测周期与容差 |
| R46-04 | 28 | 0 | 手动组默认值与生效选项对照 |
| R46-05 | 88 | 0 | 嵌套组、自动子组、默认选择、共享引用、排除与解析器引导 |
| R46-06 | 56 | 3 | 数字名称和引用、上游依赖、错误引用类型 |
| R46-07 | 36 | 0 | 非有限数值的原生往返，跨目标无法保留路由标记时拒绝依赖 |
| R46-08 | 33 | 3 | 字符串空值、空布尔或整数、null 缺省 |
| R46-09 | 0 | 0 | 工作流静态允许列表由 `go test -count=1 -run Release ./internal/ctl` 单独验证 |
| R46-10 | 47 | 0 | rcode、direct、静态选择、嵌套、自动测速五组 14 目标矩阵及排序与动态成员对照 |

## 回环和目标行为

另用仅允许回环的沙箱，从合成输入和产物提取静态组与成员，关闭代理监听和选择记录，使用随机端口及一次性密钥读取 Mihomo 的 `/proxies`。不启动测速组、动态提供方或 DNS 上游。按服务器名对齐重命名节点，同名重复项保留首次出现的位置。18 组 UDP、32 组嵌套和 12 组矩阵对照的成员顺序、选中项、隐藏状态和 UDP 能力均与预期一致。请求覆盖用例以显式请求值作为预期。

`TestR46MatrixRCode` 验证 Clash 和 Stash 保留响应码，5 个 URI 目标仅返回节点，另 7 个完整配置目标包括 Surfboard 和 Surge 4 在转换和诊断中都返回 422。`TestR46MatrixWeakDirect` 分别核对完整配置中的 DNS 降级和仅出站的无损回导，避免把额外的 DNS 设置混入节点断言。R45 排序夹具调整为源顺序与排序结果不同，未改变历史样本数。

本记录只证明列出的合成路径。原生客户端兼容性、独立 Linux systemd 主机的备份和恢复、生产上线另行验收。

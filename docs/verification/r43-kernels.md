# R43 断网内核复验

在 `7f9364a` 加第 43 轮补丁的源码副本中运行。样本由 Go 测试合成，使用空目录导出，文件重名即失败。内核检查禁用网络，不连接节点。Mihomo v1.19.32 对 Stash 和 ClashR 只提供语法参照，未验证原生客户端。文本目标由 Go 断言检查，不列入内核总数。

## R35～R42 历史样本

按 [R42 内核复验](r42-kernels.md) 顺序运行其中两段 Bash，第二段的 `Q` 指向第一段输出目录，`LINUX_S` 使用同版本、带 gVisor 的 Linux 可执行文件，Debian 固定摘要镜像已预取。两段均退出 0。

| 轮次 | Mihomo | sing-box |
|---|---:|---:|
| R35 | 64 | 30 |
| R36 | 135 | 35 |
| R37 | 167 | 37 |
| R38 | 9 | 10 |
| R39 | 45 | 22 |
| R40 | 172 | 61 |
| R41 | 137 | 73 |
| R42 | 251 | 92 |
| 合计 | 980 | 360 |

共 1,340 份。按实际后缀统计为 Clash 563、Stash 352、ClashR 65、sing-box 360。另 87 份探针独立计数，67 份非法源按预期被拒，8 份平台相关配置在 macOS 报仅限 Linux 并在断网 Linux 容器通过，12 份旧选项按 R42 脚本分别检查默认与兼容模式。

## R43 新增样本

在仓库根目录使用 macOS、Bash、Python 3 和本地 Go 模块缓存。设置环境变量 `M`、`S` 和 `GEO` 为 verge-mihomo、sing-box 和 Country.mmdb 的绝对路径。将 `geoip.dat`、`geosite.dat` 放在 Country.mmdb 同目录。此次 GeoSite 数据 SHA-256 为 `d8b751e6af6063bbacf0cbc23385fd37caac1c0e04e05292b5e97213a98ef5fc`。数据须包含 `cn` 且不含测试用 `nonexistent-xyz`，否则应核查数据差异。

```bash
(
set -euo pipefail
umask 077
unset ENABLE_DEPRECATED_LEGACY_DOMAIN_STRATEGY_OPTIONS ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER
test -x "$M" && test -x "$S"
q=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r43.XXXXXXXX")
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
export SUBWEB_R43_DUMP="$q/r43" SUBWEB_R43_PROBES="$q/probes"
GOPROXY=off go test -count=1 -run '^TestR43' ./internal/engine
cd "$q/home"
export HOME="$PWD"
python3 -I - <<'PY'
import collections, hashlib, json, os, subprocess
from pathlib import Path

sandbox = ['/usr/bin/sandbox-exec', '-p', '(version 1)(allow default)(deny network*)']
expected = {
    'r43': {'01':24, '02':112, '04':68, '05':12, '06':20, '07':47, '08':43},
    'probes': {'05':12, '06':10, '07':24, '08':1},
}
errors = {
    '05': ('conflict with',),
    '06': ('missing subsequent parameters',),
    '07': ('empty listname', 'country code could not be empty', 'missing subsequent parameters'),
    '08': ('domain is empty',),
}
for group, key in [('r43', 'SUBWEB_R43_DUMP'), ('probes', 'SUBWEB_R43_PROBES')]:
    folder = Path(os.environ[key])
    samples = sorted(p for p in folder.iterdir() if p.suffix in ('.clash', '.stash', '.clashr', '.singbox'))
    assert collections.Counter(p.name[:2] for p in samples) == expected[group]
    assert len(samples) == len(list(folder.glob('*.diag')))
    counts = collections.Counter(p.suffix for p in samples)
    if group == 'r43':
        assert counts == {'.clash':139, '.stash':121, '.clashr':8, '.singbox':58}
        assert sum('-input.' in p.name for p in samples) == 39
    else:
        assert counts['.singbox'] == 12 and sum(p.name.startswith('07-custom-') for p in samples) == 2
    with (folder.parent / (group+'.sha256')).open('x') as manifest:
        for p in samples:
            json.loads(Path(str(p)+'.diag').read_text())
            sb = p.suffix == '.singbox'
            cmd = [os.environ['S'], 'check', '-c', str(p)] if sb else [
                os.environ['M'], '-d', os.environ['HOME'], '-t', '-f', str(p)]
            result = subprocess.run(sandbox+cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=20)
            msg = result.stdout.decode(errors='replace')
            Path(str(p)+'.log').write_bytes(result.stdout)
            if group == 'r43':
                ok = result.returncode == 0 and (sb or 'test is successful' in msg)
            else:
                reasons = ('not found',) if p.name.startswith('07-custom-') else errors[p.name[:2]]
                ok = result.returncode == 1 and any(reason in msg for reason in reasons)
            if not ok:
                raise SystemExit(f'{p.name} rc={result.returncode} {msg[-500:]}')
            print(hashlib.sha256(p.read_bytes()).hexdigest(), ' '+group+'/'+p.name, file=manifest)
    print(group, len(samples), 'Mihomo', len(samples)-counts['.singbox'], 'sing-box', counts['.singbox'])
PY
printf 'Samples and logs in %s\n' "$q"
)
```

实测输出如下，命令整体退出 0。

```text
r43 326 Mihomo 268 sing-box 58
probes 47 Mihomo 35 sing-box 12
```

正向为 39 份输入和 287 份产物，均退出 0。R43-01/02/04/05/06/07/08 分别为 24/112/68/12/20/47/43 份。探针均按预期退出 1，含 12 份 `network_strategy` 冲突、10 份空规则内容、22 份空 GeoSite 名称、1 份启用 fake-ip 的空过滤项，以及 2 份客户端数据不含自定义站点的产物。非空自定义站点由转换器透传，最后两份不计作非法源。

另在仅允许本机回环的沙箱中，从 `04-system-{0,1}.{clash,stash}` 提取 DNS 段并加随机本地监听端口。通过 Mihomo 向每份配置各发送一次合成 TXT 查询，均返回 `REFUSED`（rcode 5，零应答记录）。此项只验证该查询路径，不推断 fake-ip 地址查询或其他客户端的行为。

R44 在新基线上重新运行以上命令。新增的 DNS、控制出站及模式矩阵样本独立计数，见 [R44 内核复验](r44-kernels.md)。

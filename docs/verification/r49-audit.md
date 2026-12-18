# R49 v1.0.0 审计修复验收

2026-12-18，以本地 `main` 的 `8574147` 加本轮改动验收。macOS arm64，Go 1.27.5，Node.js 24.14.1，npm 11.21.0，Docker Desktop Linux arm64 引擎 29.10.2，Compose 5.8.1。全部使用合成输入和隔离测试环境。

## 行为与兼容性

- 订阅和 Clash 规则集共用 [YAML 映射键检查](../../internal/engine/yamlcheck/keys.go)。订阅保留 R48 密度预检和建树后的节点、层数、别名限制，再检查键。原文、Base64、行首 BOM 修复路径均覆盖。规则集在根映射解码前检查整棵树，后续 `payload` 解码只接受标量或标量别名。
- 逐个映射记录显式键的节点类型和文本，遇到首个重复立即返回 `invalid YAML: duplicate mapping key`（35 字节）。不按键对累加错误。共享检查按节点和键文本总量线性遍历，响应上下文取消，不展开别名。此复杂度只描述新增检查。
- 小样本对照 yaml.v3 v3.0.5。`1` 与 `"1"` 冲突，`1` 与 `01` 的显式键文本不同。重复 `<<` 被拒绝。不同映射同名、合法覆盖、单个 `<<` 合并多个映射、标量别名和显式 `?` 标量键通过。序列、映射及其别名作键会被拒绝。详见[订阅解析限制](../configuration.md#订阅解析限制)。
- 修复前仅运行少量重复键的回归用例。订阅端原先返回带键名和行号的解码错误，规则集端原先忽略未绑定到结构体的元数据中的重复键。修复后覆盖根映射、嵌套代理、DNS 的两个策略映射、hosts、rules、锚点、未知字段、复杂键和取消。继续使用已登记的 `parse_failed`、`config_invalid`，前端错误码清单无需变更。

## 全量门禁

以下命令通过。前端和浏览器命令在当前源码的临时副本里执行，隔离依赖、产物、证书和测试数据库。

```bash
go vet ./...
go test -race -count=1 ./...
go test -count=1 ./...
npm ci --no-audit --no-fund
npm run typecheck && npm test && npm run build
node scripts/browser-gate.mjs --self-test
node scripts/browser-gate.mjs
bash scripts/verify-deployment.sh --check-unit-paths deploy/systemd
bash scripts/verify-deployment.sh --check-listener < deploy/nginx/subweb.conf
bash scripts/verify-deployment-selftest.sh --static
docker compose -f compose.yaml --env-file .env.example config --quiet
bash scripts/verify-deployment.sh
bash scripts/verify-deployment-selftest.sh
```

- 两次 Go 全量测试各通过 19 个有测试的包，含新增的 `yamlcheck`。另以 `-race -count=3 -shuffle=on` 重跑 R49、键语义、取消和服务端错误码合约测试。前端通过 17 个文件、391 个用例。Vite 提示运行时脚本 `/conf/config.js` 不参与模块打包，构建成功。
- Chrome 159.0.8154.108 验证 Vue、非 443 HTTPS、canonical、Open Graph、CSP、单尾点 Host、CORS 诊断、同源短链创建、302 跳转，以及错误 Host 和 Origin 拒绝。
- Nginx 1.29.4 回环测试使用关闭的上游。已知 Host 收到 502，未知 Host 断开并新增 444 日志。112 KiB 和 128 KiB 托管请求体到达上游，128 KiB 多 1 字节在本地返回 413。反向自测验证 IPv4 和 IPv6 的 8443 监听、错误 Compose、失效请求体上限、缺失日志、无效 Nginx 和 systemd 配置均能按预期处理。
- macOS 通过临时命令包装器将门禁生成的测试目录按原路径只读挂载到断网 Debian 容器，运行真实的 `systemd-analyze verify` 257.13。未启动主机服务或定时器。

## 1 GiB 容器实测

离线编译 Linux arm64 测试程序，逐项使用全新容器。每个容器断网，根目录只读，UID 65532，`GOMAXPROCS=4`。HTTP 测试在临时内存文件系统中创建合成数据库。每次核对指定用例通过、进程状态和 cgroup v2 计数器。

主验收共 57 个独立容器，含 6 组额外边界校准和 1 组长稳。全部满足 `memory.max=1073741824`、`memory.swap.max=0`、`cpu.max=100000 100000` 和 `pids.max=256`。退出码均为 0，`OOMKilled=false`，`oom=0`、`oom_kill=0`。表中累计分配为 `runtime.MemStats.TotalAlloc` 的增量，四路为四份输入的合计值，不含预先构造的缓冲。峰值为整个容器的 `memory.peak`，包含测试进程和夹具。耗时取 Go 子用例输出，受主机并行任务影响。

### R49 重复键

| 输入和同名键数量 | 单份字节 | 并发 | 累计分配 MiB | 峰值 MiB | 耗时（秒） |
| --- | ---: | ---: | ---: | ---: | ---: |
| 订阅 500 | 3,025 | 1 | 0.22 | 15.13 | 0.01 |
| 订阅 1,000 | 6,025 | 1 | 0.44 | 15.11 | 0.03 |
| 订阅 2,000 | 12,025 | 1 | 0.88 | 16.77 | 0.01 |
| 内联 Base64 1,500 | 12,034 | 1 | 0.71 | 17.15 | 0.08 |
| 内联 Base64 1,500 | 12,034 | 4 | 2.84 | 19.11 | 0.02 |
| 远程订阅 8,000 | 48,025 | 1 | 3.65 | 19.57 | 0.08 |
| 远程订阅 8,000 | 48,025 | 4 | 14.62 | 25.97 | 0.05 |
| Clash 规则集 2,000 | 10,021 | 1 | 0.89 | 19.54 | 0.01 |
| Clash 规则集 2,000 | 10,021 | 4 | 3.54 | 24.21 | 0.01 |
| Clash 规则集 8,000 | 40,021 | 1 | 3.67 | 22.13 | 0.02 |
| Clash 规则集 8,000 | 40,021 | 4 | 14.67 | 32.41 | 0.04 |

以上用例均拒绝整份输入。2,000 个重复键的订阅和规则集单次累计分配都低于 1 MiB，满足 64 MiB 参考线。Base64 用例将 9,025 字节 YAML 编为 12,034 字节无填充 URL 安全字符串，查询串在默认 16,384 字节限制内。

`TestR49DuplicateKeysHTTP` 使用模拟上游，对每种输入分别执行单路和四路的转换与诊断。四路共享同一个测试服务器，使用不同客户端地址，保留默认每 IP 三路限制。40 次 `/sub` 请求均验证状态码、错误码、固定文案和长度，响应无来源地址或用户键值。

| 来源 | HTTP 与错误码 | 响应体字节 | 单路峰值 MiB | 四路峰值 MiB |
| --- | --- | ---: | ---: | ---: |
| 内联 Base64 | 400 `parse_failed` | 78 | 23.88 | 25.18 |
| 远程订阅 | 502 `parse_failed` | 88 | 26.68 | 37.29 |
| Clash 规则集 2,000 | 400 `config_invalid` | 78 | 28.09 | 27.79 |
| Clash 规则集 8,000 | 400 `config_invalid` | 78 | 29.07 | 37.80 |

主验收的重复键峰值最高为 37.80 MiB。另执行下方复验脚本，23 次独立运行全部通过，重复键峰值最高为 45.44 MiB，均低于 300 MiB 参考线。合法 4 MiB 订阅保留两条通过合并覆盖命名的节点，主验收峰值 45.84 MiB。合法 4 MiB Clash 规则集返回完整 60,000 项，峰值 49.29 MiB。

### R47 与 R48 资源回归

| 用例 | 结果 | 峰值 MiB | 耗时（秒） |
| --- | --- | ---: | ---: |
| R47 sing-box 700,000 个域名 | 拒绝 | 31.87 | 0.04 |
| R47 Mihomo 单键 200,000 个模式 | 拒绝 | 49.13 | 0.19 |
| R47 四路流式规则集，每路两份 1,048,573 项 | 拒绝 | 56.44 | 0.03 |
| R47 四路块式规则集，每路两份 524,286 项 | 拒绝 | 56.44 | 0.02 |
| R47 四路合法社区列表，每路输出 60,000 条规则 | 通过 | 97.51 | 0.54 |
| R47 别名累计展开 32 MiB 边界 | 足额通过，多 1 字节拒绝 | 23.20 | 0.11 |
| R48 JSON 1,398,088 个空对象，单路 | 拒绝 | 25.45 | 0.01 |
| R48 同一 JSON，四路 | 拒绝 | 33.48 | 0.02 |
| R48 JSON 密集标量，四路 | 拒绝 | 31.45 | 0.01 |
| R48 Base64 包装 JSON，单路 | 拒绝 | 36.30 | 0.04 |
| R48 合法 JSON，四路 | 通过 | 293.39 | 0.72 |
| R48 YAML 1,398,091 个空映射，单路 | 拒绝 | 25.03 | 0.02 |
| R48 同一 YAML，四路 | 拒绝 | 49.93 | 0.07 |
| R48 YAML 块式列表，四路 | 拒绝 | 47.67 | 0.08 |
| R48 Base64 包装 YAML，单路 | 拒绝 | 34.85 | 0.05 |
| R48 合法 YAML，四路 | 通过 | 260.95 | 1.05 |

- R47 的两种 DNS 输入均在转换和诊断中被拒绝。五个引擎相关包的 22 个 `TestR47` 和 HTTP 包的 4 个 `TestR47` 通过。R48 的结构预算、边界、取消、策略语义测试和 72 个跨目标一致性子用例通过。两种合法大配置均保留 5,000 个节点，60,000 条规则用作解析负载。
- 用 `go test -overlay` 加载临时测试，复测同一引擎的四路 DNS 转换和四路诊断。16 次均返回 400 `config_invalid`，sing-box 和 Mihomo 峰值分别为 55.95 和 102.12 MiB。另有 288 次策略 HTTP 请求和 4 次密集结构 HTTP 请求通过，后者均返回 502 `parse_failed`，每次响应 88 字节。
- 额外四路校准中，含 999,993 个标量的 JSON 在解码前被拒绝，峰值 29.23 MiB。位于预算边界内的 149,998 个 JSON 空对象、99,999 个 YAML 空映射与 150,000 个 YAML 块式标量进入逐项处理，峰值分别为 435.02、153.39、228.34 MiB。300 MiB 参考线用于超限快速拒绝，不适用于所有预算内配置。

### 300 秒引擎长稳

使用 `subweb_soak` 标签运行 `TestResourceSoakR39`。四个工作协程各先完成一次 59,999 条域名规则加 MATCH 的转换，再循环执行小规则集转换。用例耗时 300.02 秒，共完成 1,128,122 次，含 4 次大规则集转换。`memory.peak=379039744`（361.48 MiB），无 OOM。最终源码复编的长稳测试程序与实际运行文件逐字节一致。未测生产 HTTP 吞吐或真实上游网络。

## 复验方式

沿用 [R47 容器说明](r47-audit.md#复验内存用例)和 [R48 测试选择器](r48-audit.md#复跑方式)复跑历史用例。以下 Bash 片段从仓库根目录复跑 R49 的资源、HTTP 和键语义用例。需要本机已有 Go 工具链、模块和脚本中指定的门禁镜像，Docker 使用 cgroup v2。镜像只提供 shell 和文件系统。

```bash
(
set -euo pipefail
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r49.XXXXXXXX")
trap 'rm -f "$work"/{parser,ruleset,httpapi,yamlcheck}.test && rmdir "$work"' EXIT
image=nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2
export CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOHOSTARCH)" GOPROXY=off
for pkg in engine/parser engine/ruleset engine/yamlcheck httpapi; do
  go test -c -o "$work/${pkg##*/}.test" "./internal/$pkg"
done
chmod 755 "$work"/*.test
run_case() {
  local test_name=$2 selector
  selector=$(printf '%s\n' "$test_name" | sed 's|/|$/^|g')
  selector="^$selector$"
  docker run --rm --pull never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --memory 1g --memory-swap 1g --cpus 1 \
    --user 65532:65532 --pids-limit 256 --no-healthcheck -e GOMAXPROCS=4 \
    --tmpfs /tmp:rw,nosuid,nodev,noexec,size=32m,mode=1777 \
    --mount "type=bind,src=$work/$1.test,dst=/check.test,readonly" \
    --entrypoint /bin/sh "$image" -ec '
      cd /sys/fs/cgroup
      test "$(cat memory.max)" = 1073741824
      test "$(cat memory.swap.max)" = 0
      test "$(cat cpu.max)" = "100000 100000"
      test "$(cat pids.max)" = 256
      result=$(/check.test -test.v -test.run "$1" -test.count=1 -test.timeout 120s)
      echo "$result"
      echo "$result" | grep -Fq -- "--- PASS: $2 "
      peak=$(cat memory.peak)
      echo "memory.peak=$peak"
      cat memory.events
      grep -qx "oom 0" memory.events
      grep -qx "oom_kill 0" memory.events
      case "$2" in *Duplicate*) test "$peak" -lt 314572800 ;; esac
    ' sh "$selector" "$test_name"
}
for v in n500 n1000 n2000 base64 base64-four remote remote-four; do
  run_case parser "TestR49YAMLDuplicateBudget/$v"
done
for v in n2000 n2000-four n8000 n8000-four; do
  run_case ruleset "TestR49ClashDuplicateBudget/$v"
done
for v in inline remote rules-2000 rules-8000; do
  for n in 1 4; do run_case httpapi "TestR49DuplicateKeysHTTP/$v/$n"; done
done
run_case parser TestR49YAMLMergeOverride
run_case ruleset TestR49ClashValidBoundary
run_case yamlcheck TestKeyIdentity
run_case yamlcheck TestKeyTraversal
)
```

## 升级前检查

已核对仓库模板和[升级清单](../operations.md#升级与回退)。`TRUSTED_PROXY_CIDR` 应留空或只信任实际反代的单地址，IPv4 用 `/32`，IPv6 及映射地址用 `/128`。Nginx 模板采用 `large_client_header_buffers 4 32k` 和 `client_max_body_size 128k`。即使短链关闭，启用 Turnstile 也须提供配对密钥。此次未读取或更改线上配置、未发布，实际对端地址、生产 Nginx 和密钥配对仍需在升级前现场核实。

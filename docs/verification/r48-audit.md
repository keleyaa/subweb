# R48 v1.0.0 审计修复验收

2026-12-18，基于本地 `main` 的 `a5d8267` 和本轮改动。主机为 macOS arm64，使用 Go 1.27.5、Node.js 24.14.1、npm 11.21.0、Docker Desktop Linux arm64 引擎 29.10.2 和 Compose 5.8.1。测试输入均为合成数据。

## 发布说明与升级检查

- 订阅在完整解码前检查 [JSON 结构和 YAML 密度](../configuration.md#订阅解析限制)。原文和 Base64 入口共用限制。超限整份拒绝，远程与内联来源分别返回 HTTP 502 和 400，错误码均为 `parse_failed`。R47 的 DNS 专项限制继续返回 HTTP 400 `config_invalid`。
- 两个 Mihomo 策略映射逐项过滤空白、空名和非法通配符并提示 `dns_policy_dropped`。严格模式返回 422 `dns_incompatible`。原先仅由语义解析器接受的 `*bar*` 改按原生域名规则拒绝。需要关键词匹配时请用 `keyword:bar`。
- 升级已有站点前须按[运维清单](../operations.md#升级与回退)在目标主机上核对以下三项。本轮只核对仓库模板与本地测试，未读取线上配置。
  1. `TRUSTED_PROXY_CIDR` 留空或只信任实际反代来源。核实 Docker bridge 对端，IPv4 用 `/32`，IPv6 和 `::ffff:` 映射地址用 `/128`。旧的宽网段会导致校验失败。
  2. Nginx 模板的 `client_max_body_size` 从 `8m` 改为 `128k`。默认查询串限制 16,384 字节，`large_client_header_buffers 4 32k` 的单个缓冲可容纳默认请求行，托管 JSON 上限为 112 KiB。调大 `CONVERSION_MAX_REQUEST_BYTES` 时，单个缓冲须放得下完整请求行，请求体上限至少为 `16 KiB + 6 × 查询串上限`，避免托管创建或轮换请求收到 413。
  3. 即使短链关闭，`init --turnstile=true` 也要求完整的站点公钥和服务端密钥。核对已保存的配对密钥或使用 `--turnstile-site-key` 与 `--turnstile-secret-stdin`。缺一项会终止初始化。

## 全量检查

以下命令均通过。前端和浏览器门禁在本次源码的临时副本中执行，隔离 npm 缓存、生成产物、测试证书和合成数据库。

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
```

- 两次全量 Go 测试各通过 18 个有测试的包。前端通过 17 个文件、391 个用例。Vite 提示运行时脚本 `/conf/config.js` 未作为模块打包，构建成功。
- Chrome 159.0.8154.108 验证 Vue、非 443 HTTPS 源、canonical、Open Graph、CSP、单尾点 Host、CORS 诊断、同源创建短链、302 跳转和错误 Host 或 Origin 拒绝。
- 静态检查得到 Nginx 监听 `ipv4 443`，systemd 单元路径与模板一致。`.env.example` 中可信代理示例为 `192.0.2.1/32`。本轮未启动 Nginx、systemd 服务或生产部署，未检验主机真实转发来源、已有站点密钥和真实客户端内核。

## 1 GiB 资源验收

用当前源码离线交叉编译 Linux arm64 测试程序。逐项创建独立容器，限制 1 CPU、1 GiB、无额外 swap、256 PID、`GOMAXPROCS=4`、UID 65532、断网、只读根目录。使用本地编译的临时静态 Go 程序作为容器入口，运行测试进程并读取同一 cgroup v2 的计数器。通过 Docker inspect 复核容器配置与退出状态。

所有表内用例的 `memory.max` 均为 1,073,741,824 字节，`memory.swap.max=0`，`cpu.max=100000 100000`，`pids.max=256`。全部退出码为 0，`OOMKilled=false`，`memory.events` 中 `oom=0`、`oom_kill=0`。耗时取 Go 测试输出，峰值取 `memory.peak`，包含运行时、输入夹具和测试入口。累计分配取 `runtime.MemStats.TotalAlloc` 增量，四路为合计值，统计时不含预先构造的独立输入缓冲区。两种内存指标不能直接相减。

### R48 订阅预检

| 输入 | 每份字节数 | 并发 | 结果 | 累计分配 MiB | 峰值 MiB | 耗时（秒） |
| --- | ---: | ---: | --- | ---: | ---: | ---: |
| JSON，1,398,088 个空对象 | 4,194,279 | 1 | 拒绝 | 0.02 | 26.80 | 0.02 |
| 同一 JSON | 4,194,279 | 4 | 拒绝 | 0.04 | 35.18 | 0.03 |
| JSON，密集标量出站 | 3,999,988 | 4 | 拒绝 | 0.04 | 35.98 | 0.02 |
| Base64 包装 JSON | 4,194,264 | 1 | 拒绝 | 20.02 | 41.38 | 0.07 |
| 合法 JSON，5,000 节点和 60,000 条路由 | 3,912,815 | 4 | 通过 | 259.92 | 269.99 | 0.78 |
| YAML，1,398,091 个空映射 | 4,194,283 | 1 | 拒绝 | 4.00 | 27.70 | 0.08 |
| 同一 YAML | 4,194,283 | 4 | 拒绝 | 16.00 | 51.73 | 0.09 |
| YAML，块式列表 | 4,194,301 | 4 | 拒绝 | 16.02 | 50.80 | 0.16 |
| Base64 包装 YAML | 4,194,260 | 1 | 拒绝 | 20.00 | 40.09 | 0.07 |
| 合法 YAML，5,000 节点和 60,000 条规则 | 4,162,750 | 4 | 通过 | 293.13 | 257.18 | 1.69 |

两组超限主用例单路累计分配均低于 64 MiB，单路和四路峰值均低于 300 MiB。合法夹具验证保留 5,000 个节点且无拒绝项。路由和规则用于施加解析负载，此项不检验将源路由逐条转换为输出规则。

- JSON 的 60,000 条路由各含对象和后缀数组，加上 5,000 个带 TLS 对象的节点，约需 130,000 个容器。结构预算取 150,000 项，总词法单元上限为 1,000,000。边界、转义键、深层数组、`endpoints`、`dns.servers`、`route.rules`、VMess 和取消测试通过。域名数组仍与 DNS 规则各自执行 4,096 的上限，不对其他路由扣减 DNS 额度。
- YAML 上限分别为 100,000 个流式集合、150,000 个流式分隔逗号、150,000 个块式条目和 300,000 个非空内容行。测试覆盖空数组、稠密 hosts、块序列、注释、单双引号、转义、BOM 修复、文档分隔符、第二份文档及取消。原有节点、层数和别名检查仍执行。额外用临时测试对照 yaml.v3 可解析的 1,310 组小样本组合，核对嵌套集合与逗号均被识别。

### R47 资源回归

| 输入 | 结果 | 峰值 MiB | 耗时（秒） |
| --- | --- | ---: | ---: |
| sing-box，700,000 个域名 | 转换与诊断均拒绝 | 36.75 | 0.06 |
| Mihomo，单键 200,000 个模式 | 转换与诊断均拒绝 | 54.57 | 0.20 |
| 四路流式 YAML 规则集，每路两份，每份 1,048,573 项 | 拒绝 | 58.46 | 0.02 |
| 四路块式 YAML 规则集，每路两份，每份 524,286 项 | 拒绝 | 62.71 | 0.02 |
| 四路合法社区规则集，每路三份 | 各输出 59,999 条域名规则及 MATCH | 109.71 | 0.49 |
| YAML 别名累计解码字节 | 32 MiB 通过，多 1 字节拒绝 | 27.01 | 0.07 |

另按包在相同限制下运行 `engine`、`parser`、`ir`、`renderer`、`ruleset` 的所有 `TestR47`，22 个顶层测试通过。用临时 Go 测试在同一个引擎上并发执行 4 次转换再并发执行 4 次诊断，复用上表两种 DNS 超限输入。16 次均返回 400 `config_invalid`，峰值分别为 60.51 和 104.60 MiB。

### 补充校准

使用临时 `go test -overlay` 在相同容器限制内检查四路并发，以下夹具用于观察预算边界内仍会分配的对象。

- 仅按容器和词法单元计数时，2,000,004 字节的 `outbounds` 含 1 个空对象与 999,993 个标量，恰好 1,000,000 个词法单元。四路峰值达 871.89 MiB。因此将顶层出站和端点数组的直接标量也计入结构预算。最终版本在完整解码前拒绝同一输入，峰值 37.64 MiB。上表的带额外空白版本已作为长期回归用例保留。
- 149,998 个空出站对象加根对象和数组恰好 150,000 个容器，四路峰值 443.16 MiB。YAML 的 99,999 个空映射加外层列表以及 150,000 个块式标量，四路峰值分别为 167.90 和 240.98 MiB。这些输入通过结构检查后按无效节点逐项计数。300 MiB 参考线适用于超限快速拒绝，不能作为所有允许输入的内存上界。

## 策略键一致性

`TestR48MihomoPolicyKeys` 同时检查两个映射的语义策略和 `InvalidPolicyNames`。无效项占用共享额度。普通模式只移除无效段，避免原生目标对同一项重复计数。`TestR48PolicyConsistency` 和 `TestR48ProxyPolicyConsistency` 共有 72 个跨目标子用例，检查 sing-box、Clash、Stash、ClashR 的输出、转换与诊断告警、严格模式状态。

- `a.com, b.com,c.com` 保留 `a.com` 和 `c.com`。`+.example, rule-set:missing` 只保留后缀。`geosite:cn, private` 只保留 `cn`。
- 域名开头的混合键只认精确小写的引用前缀。`+.example,RULE-SET:missing` 保留字面域名。键首集合前缀仍不区分大小写，分组列表保留截断规则。
- 保留原生配置的 Clash 和 Stash 可直接输出合法同级项。ClashR 另有自身的策略省略。sing-box 普通策略可能独立触发 `dns_pool_approximated`，因此也用代理专用策略隔离检查非法项导致的 422。合法的混合大小写字面域名可通过该严格模式用例。

临时 HTTP 测试通过 `/sub` 处理器和模拟上游，覆盖 9 个非法键 × 2 个映射 × 4 个目标 × 4 种请求，共 288 次。普通转换和诊断均为 200，诊断包含 `dns_policy_dropped`，`strict=1` 的转换和诊断均为 422 `dns_incompatible`。另对两种约 4 MiB 的密集输入发送转换和诊断请求，4 次均为 502 `parse_failed`，错误体不超过 256 字节且不包含来源地址。

## 300 秒引擎长稳

用最终代码编译 `subweb_soak` 测试程序，在与资源用例相同的断网容器限制下运行 `TestResourceSoakR39`。4 个工作协程各先完成一次 59,999 条域名规则加 MATCH 的转换，再循环转换小规则集。300.02 秒内共完成 1,500,022 次转换，含 4 次 60,000 条规则的转换。`memory.peak` 为 401,838,080 字节（383.22 MiB），`oom=0`、`oom_kill=0`、`OOMKilled=false`，退出码 0。该结果覆盖引擎循环，未测生产 HTTP 吞吐或上游网络。

## 复跑方式

从仓库根目录运行。离线编译要求已经缓存 Go 模块和工具链。每次只在一个新容器内执行一个子用例，防止前一个用例的 `memory.peak` 影响下一项。以下编译命令可用于替换 [R47 离线容器示例](r47-audit.md#复验内存用例)的工作目录初始化和编译部分。

```bash
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r48.XXXXXXXX")
trap 'rm -f "$work/parser.test" "$work/engine.test" "$work/ruleset.test" "$work/soak.test" && rmdir "$work"' EXIT
export CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOHOSTARCH)" GOPROXY=off
go test -c -o "$work/parser.test" ./internal/engine/parser
go test -c -o "$work/engine.test" ./internal/engine
go test -c -o "$work/ruleset.test" ./internal/engine/ruleset
go test -tags subweb_soak -c -o "$work/soak.test" ./internal/engine
chmod 755 "$work/"*.test
```

沿用 R47 的 `run_case` 时保留本地缓存的镜像设置，将入口的 `-test.timeout 120s` 改为 `-test.timeout 420s`，并将固定的 `TestR47` 通过断言改为核对所选测试全名。每次都应看到指定子用例通过，不能仅看进程退出码。R47 的六个选择器保持不变。下表给出新增选择器，分隔符 `/` 两边分别匹配父测试和子测试。

| 测试程序 | `-test.run` 选择器 | 用途 |
| --- | --- | --- |
| `parser.test` | `^TestR48JSONLarge$/^single$` | 另将 `single` 分别替换为 `four`、`scalars`、`base64`、`valid` |
| `parser.test` | `^TestR48YAMLLarge$/^single$` | 另将 `single` 分别替换为 `four`、`block`、`base64`、`valid` |
| `engine.test` | `^TestR48` | 两种映射跨目标检查与结构错误 |
| `soak.test` | `^TestResourceSoakR39$` | 300 秒引擎长稳，超时 420 秒 |

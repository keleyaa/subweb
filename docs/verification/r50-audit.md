# R50 v1.0.0 审计修复验收

2026-12-18，在 `codex/r50-audit-fixes` 分支，以 `ce637c7` 加本轮未提交改动验收。实施顺序为阶段 1、2、3、4。全部测试使用合成输入、临时副本或隔离容器，未连接香港服务器，未提交、推送或部署。旧目录 `/Users/li/Desktop/GitHub/subweb` 保持原状。

环境为 macOS arm64、Go 1.27.5、Node.js 24.14.1、npm 11.21.0、Docker Desktop Linux arm64 引擎 29.10.2、Compose 5.8.1。浏览器门禁使用 Chrome 159.0.8154.108。

## 实施结果

| 阶段 | PRD 项目 | 实施与验证 |
| --- | --- | --- |
| 1 | P0-1 | 新增共享 YAML 解码器，先预扣展开预算再构建结果，集合解码不调用 `yaml.Node.Decode`。映射查重采用线性索引，支持标量别名键、局部覆盖和多源 merge 优先级。规则集直接定位并提取 `payload`。覆盖唯一键取消、二进制别名、DAG、键语义和错误码。 |
| 1 | P0-2 | 订阅与规则集共用密度预检，覆盖 NEL、LS、PS、无逗号 flow、块映射和显式块标量键。规则集增加全树节点、深度及别名限制。完整约 4 MiB 输入在建 AST 前拒绝。 |
| 2 | P0-3 | 常见 YAML 标量直接构造节点。解析器和 IR 增加 ALPN、头部、路径、host、WireGuard、插件和 XHTTP extra 的基数、深度及字节预算。URI、JSON 和常见 YAML flow 字段在大对象分配前拦截。覆盖九类攻击输入及合法边界。 |
| 2 | P2-1 | DNS 规则正则编译与匹配共用次数、长度、耗时预算，并检查上下文取消。静态表达式的逐段处理也受预算约束。 |
| 3 | P1-1 | Nginx 增加 50 秒 upstream keepalive、128 KiB 请求体缓冲、24 KiB 响应头缓冲和最多约 8 MiB 响应内存缓冲，禁止响应临时文件。真实代理验证长 302、请求体零落盘和慢客户端。 |
| 3 | P1-2 | 关闭隐式解压，分别限制压缩线缆与解压后字节。手动 gzip 读取拒绝损坏、多成员及尾随数据，保持短错误和超时分类。覆盖 FEXTRA、空 DEFLATE 和压缩炸弹。 |
| 3 | P1-3 | 转换及托管接口增加 IPv6 `/48` 聚合限速和并发保护。聚合桶先检查，避免用大量 `/64` 污染客户端桶。覆盖 2,500 个 `/64`、托管读写及其他客户端独立性。 |
| 3 | P2-2 | 公网来源要求有效多标签主机名，单标签及保留内部后缀在 DNS 解析前拒绝。托管接口查询串精确使用正值 `CONVERSION_MAX_REQUEST_BYTES`，覆盖 4,096 与 4,097 字节边界。 |
| 4 | P1-4 | 显式使用 UTC 壁钟，缓存增量计算要求 cutoff 不早于起点，并防御负数计数。壁钟回拨后重新统计活跃链接。PRD 的原始时钟前提需更正，见下文。 |
| 4 | P1-5 | 容器维护识别 running、restarting、paused、stopped、created、dead 和不存在等状态。一次性写容器使用唯一名称，取消时先限时清理，再按适用状态重启。未知或歧义状态拒绝写入。覆盖状态矩阵和取消路径。 |
| 4 | P2-3 | Turnstile 使用 `retry: 'never'`，空 widget ID 显示重试状态，错误时移除旧 widget 并屏蔽旧回调。覆盖初始化失败、错误后恢复和 reset。 |
| 4 | P2-4 | 补齐 Docker systemd 依赖，锁有界等待 45 秒，热备采用 30 秒 idle 与 10 分钟总上限。规范化管理 socket，旧 Redis 估算到期时间允许同链接正值 ±2 ms 幂等误差。清理禁用功能休眠密钥，恢复和校验支持信号取消及临时文件清理，尽力保留数据库 UID/GID，维护入口解耦运行配置，smoke 健康检查等待增至 45 秒。 |

具体限制见[配置说明](../configuration.md)，维护行为和上线要求见[运维说明](../operations.md)。

## PRD 前提修正与实施选择

- **P1-4 的原始单调时钟描述不成立。** 当前 Go 标准库中 `Time.UTC()` 调用 `setLoc()`，后者调用 `stripMono()`，已移除单调时钟。本轮不能据此宣称复现了 PRD 所述的原始漏洞。仍实施显式 `Round(0)` 和 cutoff 防御，并验证壁钟回拨及容量准确性。
- `paused` 实例停止后完成写入并保持停止，符合 PRD 允许保留原停用意图的选择。原本运行或 restarting 的实例在写入与清理完成后恢复运行。取消可能发生在数据已应用之后，操作返回取消不能代表数据从未改变。
- 大型 YAML 的标准编码路径在最大合法夹具中曾出现约 853 MiB 峰值。新增对至少 100,000 个节点的生成树进行有界编码的路径，以满足资源验收。小配置继续使用 yaml.v3。语义对照覆盖数字、空值、时间、二进制、Unicode、空集合及长映射键，长键使用显式 YAML 键语法。
- 10 万项 map 的补充测试曾测得分配 43,618,208 字节，超过 PRD 的 40 MiB 门槛。预分配映射节点切片后通过同一回归，未放宽门槛。
- YAML 字段预检只对根代理列表中的字段生效。未知元数据内的同名 `proxies`、`alpn` 或 `extra` 不应误触节点限制，相关回归覆盖块式与 flow 根映射。复杂键语法仍由后续 AST 检查负责。
- gzip 仅接受单成员且无尾随数据。`CUSTOM_BACKEND_ENABLED` 保持既有默认开启，公网部署可以显式关闭。
- Nginx 保留既有 `crit` 错误日志隐私策略及固定的失败访问日志，避免把 URL 和凭据写入诊断日志。响应内存缓冲约 8 MiB，超过缓冲的更大响应仍可能产生背压。

## 全量门禁

以下命令通过。前端与浏览器命令在当前源码的临时副本执行，依赖、构建产物、证书、浏览器配置和合成数据库均与工作目录隔离。

```bash
go vet ./...
go test -race -count=1 ./...
npm ci --no-audit --no-fund
npm run typecheck && npm test && npm run build
node scripts/browser-gate.mjs
bash scripts/verify-deployment.sh
bash scripts/verify-deployment-selftest.sh
bash scripts/verify-deployment.sh --check-unit-paths deploy/systemd
docker compose -f compose.yaml --env-file .env.example config --quiet
bash scripts/verify-resource-r50.sh
```

- Go 全量竞态测试包含 19 个有测试的包，覆盖现有 R47、R48、R49 和新增 R50 用例。`scripts/fixtures/r50-nginx` 可编译。
- 前端 17 个文件、393 个用例通过，类型检查与构建成功。Vite 对运行时 `/conf/config.js` 保留既有非模块脚本提示。
- 浏览器验证 Vue、非 443 HTTPS、canonical、Open Graph、CSP、单尾点 Host、CORS 诊断、同源短链创建和 302 跳转。双尾点 Host 返回 421，外站或错误端口 Origin 返回 403。
- 真实 Nginx 1.29.4 代理通过 8,192 字节 `Location` 的 302。64 与 112 KiB POST 后 `client_body_temp` 无文件。既有 128 KiB 上限与多一字节拒绝用例继续通过。
- 2 MiB 响应的慢客户端测试中，后端完成写入约 0.8–13.2 ms，低于 1 秒。测试通过限制 TLS 客户端接收缓冲并暂停读取制造背压，断言后端完成信号。
- 部署自测覆盖 IPv4、IPv6、443、8443、必需指令缺失、错误 Compose、无效 Nginx 和 systemd 配置。自测日志中的故意失败属于预期拒绝路径。
- macOS 通过临时包装器把门禁生成目录按原路径只读挂载至断网 Linux 容器，执行真实 `systemd-analyze verify`。未启动本机或生产服务、定时器。

## 1 GiB Linux 容器验收

复验入口为 [verify-resource-r50.sh](../../scripts/verify-resource-r50.sh)。脚本为 Docker 架构交叉编译测试程序，按阶段顺序在独立容器运行。每次检查实际 cgroup v2 配置和内存事件。

| 项目 | 实际限制 |
| --- | --- |
| 内存 | `memory.max=1073741824` |
| Swap | `memory.swap.max=0` |
| CPU | `cpu.max=100000 100000` |
| 进程 | `pids.max=256` |
| Go 并发 | `GOMAXPROCS=4` |
| 隔离 | 断网、只读根目录、UID 65532、移除 capabilities、禁止提权 |
| 临时文件 | `/tmp` 为 64 MiB tmpfs |

每组均要求测试成功、`oom=0` 和 `oom_kill=0`。节点攻击与标量渲染组要求整个容器峰值小于 256 MiB，其余组小于 300 MiB。峰值包含测试进程与预构造夹具。

| 阶段 | 测试组 | 峰值字节 | 峰值 MiB |
| --- | --- | ---: | ---: |
| 1 | `engine/parser` YAML 预检、展开、取消与合法解析 | 111,063,040 | 105.92 |
| 1 | `engine/ruleset` 规则集预检与取消 | 65,007,616 | 62.00 |
| 1 | `engine` 引擎错误映射与取消 | 46,452,736 | 44.30 |
| 1 | `engine/yamlcheck` 共享解码器语义与预算 | 9,601,024 | 9.16 |
| 2 | `engine/parser` 节点字段攻击与边界 | 105,279,488 | 100.40 |
| 2 | `engine/pipeline` DNS 正则预算 | 16,977,920 | 16.19 |
| 2 | `engine/renderer` 10 万标量 slice 与 map | 62,316,544 | 59.43 |
| 2 | `engine/renderer` 大型 YAML 语义、取消和输出上限 | 154,103,808 | 146.96 |
| 2 | `engine/renderer` 最大合法渲染夹具 | 232,079,360 | 221.33 |
| 3 | `netguard` 线缆预算、gzip 与解析前主机名拒绝 | 23,236,608 | 22.16 |
| 3 | `ratelimit` IPv6 聚合桶与并发保护 | 9,457,664 | 9.02 |
| 3 | `httpapi` 托管接口、隔离与查询边界 | 29,179,904 | 27.83 |
| 4 | `app` socket 路径与进度超时 | 18,837,504 | 17.96 |
| 4 | `ctl` 维护状态、取消、锁与密钥 | 41,594,880 | 39.67 |
| 4 | `store` 壁钟回拨与旧 Redis 幂等 | 14,184,448 | 13.53 |
| 1 | `engine/parser` R47–R49，29 个独立容器的最大值 | 311,492,608 | 297.06 |
| 1 | `engine/ruleset` R47–R49，11 个独立容器的最大值 | 106,336,256 | 101.41 |
| 1 | `engine` R47–R49，10 个独立容器的最大值 | 51,474,432 | 49.09 |

主验收共 65 个独立容器，另以 1 个容器补测最终的内联别名夹具，合计 66 个容器全部退出成功且无 OOM。R50 新增专项最大峰值 221.33 MiB，包含历史四路合法大配置的整轮最大峰值 297.06 MiB。历史 JSON 四路合法夹具接近 300 MiB 门槛，当前结果保留约 3 MiB 余量，后续工具链或夹具变化需重新实测。

### 专项观察

- 订阅与规则集各 50,000、150,000 个唯一键，单路和四路均在 200 ms 内完成或响应 50 ms 上下文取消。
- 订阅预检覆盖约 4 MiB 显式块标量键的 flow、块序列、分行键及序列键。规则集覆盖约 4 MiB 无逗号 flow、NEL、LS、PS，及深度 8,000 输入。单路与四路均在建 AST 前拒绝。
- 远程 1 MiB、近 4 MiB 二进制别名和内联 Base64 DAG 拒绝。内联夹具为 9,399 字节 raw、12,532 字节 Base64，表示 150,000 次二进制叶子展开，单路与四路均经 Convert 和 Inspect 验证内联 400、远程 502 及固定短 `parse_failed`。最终补测容器峰值为 22,814,720 字节，即 21.76 MiB。二进制预算在解码前按每次引用预扣，远程输入每路累计分配小于 32 MiB。
- 节点字段输入涵盖近 4 MiB XHTTP extra、约 3.8 MB ALPN、1.2 MB host、1.6 MB VMess、2 MB sing-box、400 KiB Mihomo 浮点数组、各 3 MiB Surge 头部与 ALPN，以及 SIP003 插件参数。单路、四路均被拒绝或拦截，每路累计分配小于 32 MiB、额外存活堆小于 16 MiB。
- 10 万个 float64、uint64、nil 的 slice 与 map 累计分配分别为 17,715,224 和 36,118,120 字节，均小于 40 MiB，覆盖 `1.5`、`0`、`null` 和大 uint64 的语义。
- 最大合法解析夹具保留 5,000 节点和 20,000 hosts。最大合法渲染夹具另含 60,000 规则、500,000 个组成员引用，在同一容器依次渲染 Clash、sing-box、Surge。输出分别为 13,692,503、19,492,730、7,923,781 字节。
- 历史 R47、R48、R49 的引擎、解析器和规则集回归在相同容器限制下重跑，涵盖四路合法大 JSON/YAML、锚点与 merge 语义。初次整包运行峰值约 390 MiB，逐项隔离后四路合法 YAML 仍约 375 MiB。字符串直接复用，省去逐项标量解码器与缓存后，同一 YAML 夹具降至 288.14 MiB。
- socket 进度和停滞测试使用缩短的测试时间窗口。维护容器状态矩阵使用命令 runner 模拟，ExecRunner 的取消信号另以真实子进程验证。Redis 误差边界通过合成导入记录验证。

## 验收范围与未验证项

本地代码、前端、代理、部署配置和上述 1 GiB 夹具验收通过。资源数据来自独立编译测试程序，未构建并压测完整生产服务镜像，未测四路同时执行最大合法渲染夹具，未进行生产吞吐或长期稳定性测试。

未验证真实 Cloudflare 网络、香港宿主机实际 Nginx/systemd 配置、生产 `.env`、服务 UID/GID、备份数据或运行状态。未对真实 paused/restarting 生产实例执行恢复演练，也未进行生产 Redis 迁移。上述范围不能据本地门禁推定通过。

## 香港上线提醒

镜像更新时必须同步更新宿主机配置，不能只替换镜像。本轮仅更新仓库模板与说明，以下生产操作尚未执行，需在明确授权的上线范围内完成。

1. 同步 `deploy/nginx/subweb.conf` 的 R50 变更，保留线上域名、证书和实际路径，然后执行 `nginx -t && systemctl reload nginx`。
2. 同步 `deploy/systemd/subweb-backup.service` 至实际单元路径，包含 `Requires=docker.service` 与 `After=docker.service subweb.service`，执行 `systemctl daemon-reload`。
3. 核对生产 `TRUSTED_PROXY_CIDR` 为实际单地址，并按业务需要决定是否关闭 `CUSTOM_BACKEND_ENABLED`。
4. 按[香港线上 R50 运维清单](../operations.md#香港线上-r50-必须同步宿主机配置)验证长短链目标 302、托管写入、备份及 `verify-backup`。

复跑需要已有 Go 工具链、模块、Docker cgroup v2 及脚本固定的门禁镜像。完整部署门禁还需要 Linux 的 `systemd-analyze`，macOS 可以使用前述容器包装方式。容器中仅使用合成数据。

# R51 审计修复验收

本轮依据 `docs/FIX-PLAN-v1.0.0-audit-r51.md`，以 `f78378e` 为修复前基线，按四阶段实施 14 项修复。验证日期为 2026-12-18，环境为 macOS arm64 开发机与 Docker Linux arm64。全部输入、域名、密钥和数据库均为隔离测试夹具，未连接香港线上主机，未发布镜像。

## 修复范围

| 阶段 | PRD 项目 | 落地行为与主要回归 |
| --- | --- | --- |
| 1 | P0-1 | YAML 两遍解码同步计费别名和容器，先校验原生 DNS 再克隆，默认转换释放原生 DNS。覆盖 80,000 map alias DAG、无 alias 的超量原生 DNS、锚点和 merge 历史用例 |
| 1 | P0-2 | 全部文本目标使用有界增量写入，URI 原文限 48 MiB、Base64 输出限 64 MiB，节点附加映射聚合限 8 MiB。覆盖七目标、单路与四路放大输入 |
| 1 | P1-2 | 渲染限制映射为 `422 config_invalid`，输入标量预算统一为 64 MiB。合法 200 节点、约 18 MiB 组成员加约 18 MiB 规则成功渲染 |
| 1 | P2-2 | YAML 在 20,000 节点启用逐集合编码，保持二进制、控制字符、标量类型和 60 层嵌套语义。标准与大体积路径均经过实际 `RenderContext` 回归 |
| 2 | P1-1 | JSON 解码结束立即归还槽位，管理员、持有者查询与紧急删除各有独立池，持有者与删除池另限单 IP 和 IPv6 `/48` 各 2 路，忙响应带 `Retry-After` |
| 2 | P2-3 | 正则编译取消、超时和预算错误分别透传，语法错误继续按原约定处理 |
| 2 | P2-4 | Surge 超过 64 项 `xhttp-header` 仅丢弃该节点，100 条合法节点继续保留 |
| 2 | P2-6 | 压缩线缆和解码大小先于取消结果检查，补齐裸 `home.arpa`、所有编码头、多成员及尾随 gzip 回归 |
| 3 | P1-4 | 自动删除的 409 竞态短暂等待重试，离线备份使用 `subweb-bkop-*` 并在取消后独立清理，拒绝 oneoff 与多个服务容器，清理失败保持停止并给出人工处理信息 |
| 3 | P2-1 | CLI 子进程采用独立 PGID，取消仅向子进程发送一次 SIGINT，三个 systemd 服务均设 `KillMode=mixed` |
| 3 | P2-5 | 恢复时数据库和路径锁同步继承现有库或数据目录属主，已同属主跳过 chown，特定权限和不支持错误按 PRD 容错 |
| 3 | P2-7 | 迁移输入接收上下文，取消关闭可关闭的输入流并等待回调结束，逐条解析继续检查取消 |
| 4 | P1-3 | 发行包打包并校验四份可执行脚本，Nginx 验证采用纯配置上游，删除 Go 夹具及工具链依赖 |
| 4 | P2-8 | 规范化七项 Nginx 指令、只读临时目录与 warn 日志、完整 2 MiB 慢客户端探针、静态和运行时负样本。补齐托管 GET 的网络隔离以及 4,096/4,097 字节成对边界 |

## 实现取值和兼容性

- 原生 DNS 深度采用 64。PRD 给出的 32 是建议值，本轮保留了必须通过的合法 60 层嵌套。节点、容器和字符串预算仍分别硬限为 40,000、5,000 和 8 MiB。
- 渲染预算反射遍历深度为 160，计入 Go 接口与指针包装。输入 YAML 语法深度仍限 64，逐集合 YAML 编码缩进限 160。
- 达到 128 KiB 的订阅 YAML，其建树、解码和 profile 提取阶段在进程内单槽排队，等待可取消并计入原有截止时间。网络抓取、小 YAML 和其他格式仍可并发。此选择降低四路合法 YAML 的重叠堆峰值，会增加大 YAML 同时到达时的排队时间。
- sing-box JSON 在全量结构预检后只解码实际使用的 outbounds、endpoints 与 DNS，避免为未使用的 route 构造通用映射。
- 5,000 节点夹具对 `v2rayn`、`v2rayng`、`mixed`、`shadowrocket`、`surge`、`loon`、`quanx`、`quan` 的输出 SHA-256 与未修改的 `f78378e` 完全一致。固定基线值保存在 `internal/engine/renderer/compat_r51_test.go`。

## 验证命令

在仓库根目录执行以下检查。

```bash
go vet ./...
go test -race -count=1 ./...
docker compose -f compose.yaml --env-file .env.example config --quiet
node scripts/browser-gate.mjs --self-test
bash scripts/verify-resource-r51.sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o /tmp/subweb-r51-linux-amd64 ./cmd/subweb
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o /tmp/subweb-r51-linux-arm64 ./cmd/subweb
```

上述检查均通过。最终 alias 夹具尺寸调整后，另跑 `go test -race -count=1 ./internal/engine -run '^TestR51AliasConversion$'` 通过。没有修改前端源文件，本轮运行浏览器门禁自检，未声称重跑前端构建或真实浏览器交互。

修复前的红灯证据包含 `TestR51AliasContainers` 未拒绝复杂输入，以及 `TestR51LargeYAMLBinary`、`TestR51RenderInputBudget`、`TestR51LargeYAMLThreshold` 失败。其后先修复测试导入路径错误再复验渲染回归。这里仅记录这些已观察到的失败，不将测试编译错误计为功能回归证据。

## 1 GiB 容器资源验收

脚本为每个夹具独立启动容器，并读取真实 cgroup v2 值。约束为 `memory.max=1073741824`、`memory.swap.max=0`、`cpu.max=100000 100000`、`pids.max=256`、只读根文件系统、UID/GID `65532`、无网络、`GOMAXPROCS=4` 和 64 MiB `/tmp`。每组均断言 `memory.peak < 262144000`、`oom=0`、`oom_kill=0`，门槛未放宽。

共启动 123 个独立 cgroup，122 组实际执行并通过，1 组因 UID 65532 跳过 root 专用属主测试。脚本会拒绝未匹配子测试的筛选表达式，七种文本目标共 14 个单路与四路放大用例均实际执行。全部容器未发生 OOM，最高 `memory.peak` 为 **223,600,640 字节（213.24 MiB）**，对应 `^TestR50Maximum`。

| 用例 | 最大 memory.peak / MiB |
| --- | ---: |
| 404 字节 alias，内联与远程、单路与四路 | 21.66 |
| 七目标文本放大，单路与四路 | 39.47 |
| 合法 200 节点及两组约 18 MiB 内容 | 190.45 |
| R50 最大合法完整配置 | 213.24 |
| 历史四路合法大 YAML | 122.77 |
| 历史四路合法大 JSON | 125.34 |

alias 解码单测记录耗时 972.958 微秒、分配 520 字节。六组转换耗时为 1.67–2.78 毫秒，纯内联夹具另断言十源总长为 5,409 字节且 `Fetcher=nil`。文本放大单路总分配最多 7.02 MiB，四路最多 28.06 MiB。合法大配置实际输出 38,729,391 字节。

逐组结果见 [资源验收数据](r51-resource.tsv)，数值单位为字节。历史用例按具名测试及大输入子用例独立运行，峰值不跨容器累加。跳过的 Linux root 属主集成另行执行，详见下节。

放大用例的每个源为 98,202 字节，两源共 196,404 字节，500 个节点引用 60,000 个引号组成的附加字段。合并后的 8 MiB 聚合预算使其在进入渲染前返回 `422 config_invalid`。渲染器本身另外检查有界 writer 的截断、粘滞错误、取消与输入预算，URI 采用精确长度的一次 Base64 目标分配。

## 安全与运维专项

- HTTP 回归覆盖八路慢转换读后释放，以及同 IP 慢速未认证请求超过配额后的拒绝。独立管理员创建、持有者状态与删除继续可用。R51 当时未独立覆盖 IPv6 `/48` 跨 `/64` 的托管 JSON 读槽，该缺口由 R52 的 `TestR52ManagedIPv6Readers` 补齐。
- `TestR50NetworkIsolation` 现实际调用 `GET /managed/<token>`，覆盖同 `/48`、其他 IPv6 `/48` 和 IPv4。`TestR51ManagedBoundary` 覆盖 4,096 字节成功与 4,097 字节 413。
- ctl 自动删除竞态、取消清理与 oneoff 拒绝通过可控 Runner 验证命令序列。`ExecRunner` 另外启动真实子进程，检查 PGID 等于子进程 PID 且不同于父进程组，并验证仅收到一次 SIGINT。未将 Runner 测试描述为真实 Docker 生产备份恢复演练。
- `TestR51RestoreOwnership` 另在 Linux root 隔离容器内运行，验证缺失数据库继承目录 `65532:65532`、已有数据库保留 `65533:65533`，两种情形均检查数据库与 `.lock`。容器无网络、只读根文件系统，仅给合成临时目录和 `CHOWN`、`DAC_OVERRIDE` 能力。正常 UID 65532 资源门禁会跳过此 root 专用测试。
- `TestR51PreserveOwnership` 检查相同属主不调用 chown，`EPERM`、`ENOTSUP`、`EOPNOTSUPP`、`ENOSYS`、`EINVAL` 容错，`EIO` 继续失败。特殊文件系统降级后实际服务能否读取仍需在相应宿主机核对。
- 迁移 reader 覆盖预取消和内存 `io.Pipe` 阻塞期间取消。R51 未验证真实阻塞 fd 0，不能据此推断生产 `os.Stdin.Close()` 可以中断读取。R52 增加可取消输入适配器、真实 OS 管道和二进制 SIGINT 验证。

## 发行包和 Nginx 实测

按 `.github/workflows/release.yml` 实际清单，在独立目录构造 Linux 发行包，包含二进制、Compose、`.env.example`、许可证、四份脚本、Nginx/systemd 模板、四份离线手册及转换后的 README。校验脚本可执行位和内容一致。目录不含 `go.mod`、`go.sum`，受控 `PATH` 下 `command -v go` 失败，再执行两份完整验收脚本。

```bash
test ! -e go.mod && test ! -e go.sum
! command -v go
bash scripts/verify-deployment.sh
bash scripts/verify-deployment-selftest.sh
```

两份脚本均通过。本机无原生 systemd，`systemd-analyze` 使用隔离 Linux 容器中的真实分析器，挂载单元只读并传入 `SYSTEMD_UNIT_PATH`。这验证单元语法和约束，未启动 systemd PID 1 或实际定时器。

Nginx 使用固定摘要 `4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2` 的隔离镜像。测试只将前端监听映射到 `127.0.0.1` 随机端口，使用自签测试证书。后端为容器内纯 Nginx 配置，临时文件目录只读绑定，错误日志在测试副本中升到 warn。

443/8443 与 IPv4/IPv6 共四轮完整正样本均通过。慢客户端耗时为 3.999398–4.005535 秒，上游完成耗时为 0.005–0.010 秒，每轮均接收完整 2 MiB。两种错误缓冲配置分别经静态检查与独立运行时探针拒绝。

| 探针 | 结果 |
| --- | --- |
| 8,192 字节 Location | 完整接收，HTTP 302 |
| 64/112 KiB POST | HTTP 200，确认文本匹配，无临时文件尝试 |
| 112/128 KiB 托管 POST 及 128 KiB + 1 | 前两项转发至隔离上游，超限在 Nginx 返回 413 |
| 慢客户端完整响应 | HTTP 200，精确 2,097,152 字节，客户端至少 2 秒，上游少于 1 秒完成，无临时文件尝试 |
| `client_body_buffer_size 8k` 加正确值注释 | 规范化静态检查失败，跳过静态检查的独立运行时探针仍失败 |
| `proxy_buffering off` 加正确值注释 | 规范化静态检查失败，独立运行时探针检出上游被慢客户端占用 |
| 非默认 8443、IPv4/IPv6 与未知 Host | 通过，未知 Host 留下新鲜 444 且未进入上游 |
| 错误 Compose、Nginx、systemd 和空验收脚本 | 均被负样本门禁拒绝 |

慢探针在握手前用容器 sysctl 限制 TCP 接收窗口，并设置 16 KiB 发送缓冲，避免回环 TCP 自动调优吞下整份 2 MiB 响应而使 `proxy_buffering off` 假通过。该参数仅用于验收容器，未修改宿主机 sysctl 或线上模板。

## R50 验证口径勘误

1. R50 在请求完成后搜索临时文件，无法证明请求过程中从未落盘。本轮只读临时目录、warn 日志和 8 KiB 运行时负样本共同提供证据。
2. R50 慢客户端探针未校验完整 2 MiB。本轮读取全响应、核对字节数、耗时和上游日志，并用关闭缓冲的运行时负样本证明门禁有效。
3. R50 网络隔离测试当时只覆盖转换和托管创建。本轮新增真实托管 GET 隔离调用。
4. R50 的低查询上限测试仅验证 4,097 字节拒绝。本轮增加 4,096 字节成功边界。
5. R50 使用过 300 MiB 的历史最大配置门槛。本轮严格执行所有组低于 250 MiB，并通过大 YAML 阶段排队与 JSON 按需解码降低历史夹具峰值。

## 未覆盖范围和上线提醒

本轮没有重跑长稳、真实客户端连接或生产应用镜像的整栈压力测试。资源数字来自交叉编译的测试二进制和合成夹具，不能作为四路同时渲染最大合法完整配置的容量保证。真实 Docker 维护命令、systemd 停机与定时触发仍需在独立 Linux 演练或正式上线窗口核对。

香港上线时，除更新镜像，还须合并宿主机 `deploy/nginx/subweb.conf`，验证后重载 Nginx。同时同步 `deploy/systemd/subweb.service`、`subweb-backup.service`、`subweb-backup-verify.service` 三个服务单元并执行 `systemctl daemon-reload`，保留实际域名、证书、端口和安装路径。核对 `.env` 中 `TRUSTED_PROXY_CIDR` 单地址及 `CUSTOM_BACKEND_ENABLED`。本轮未执行这些线上操作，未推送提交或发布制品。

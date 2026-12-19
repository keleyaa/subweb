# R53 修复与验收记录

本轮以本地 `main` 的 `056f81f` 为起点，按 R53 PRD 的四阶段在 `codex/r53-audit-fixes` 实施。验收使用 Go 1.27.5、Linux arm64 容器和合成订阅。Linux amd64、arm64 发行二进制均已构建。

## 问题与实现映射

| 问题 | 实现 | 验证 |
| --- | --- | --- |
| P0-1 | 块标量按父结构缩进确定内容边界，处理显式缩进、引号 EOF 与带引号密集流式内容。订阅和规则集共用大 YAML 单槽。ASCII LF 预检避免逐 rune 扫描整条长行，并兼容 CR、NEL、LS、PS | 3.62 MiB 变体直接预检，两个真实入口及并发叠加，合法块标量和 Unicode 换行回归 |
| P0-2 | DNS fragment 在切分前限制 4,096 B、64 个分隔符，Surge 解析与编码路径共同校验 | 4 MiB `#&&...` 的 4 源乘 4 转换并发 |
| P0-3 | ports 最多 64 段、ECH 最多 16 KiB，host/ports/ECH 展开集合计费。ECH 单遍去空白并生成规范 PEM | 35 个 ports、15 个 ECH 节点四并发，端口与 PEM 边界 |
| P0-4 | merge 和字段遍历共享总步数预算、路径防环，限制 merge 序列层级。所有 proxy 共用字段遍历成本 | alias DAG、500-proxy 共享 DAG、嵌套 merge 与取消 |
| P0-5 | DNS proxy policy 预先规范化，建立精确域名与后缀索引，keyword 保持声明次序，按 host 缓存结果。匹配和 DNS 循环响应取消 | 30 WG 节点共 6,000 peer，4,000 大写策略，混合优先级和预取消 |
| P0-6 | sing-box 流式 JSON 采用 `AllowInvalidUTF8(true)`，将非法 UTF-8 按既有 JSON 语义替换 | YAML `!!binary /+8=` 完整引擎转换及编码单测 |
| P1-1 | writer 容量受输出预算约束。大型标量 JSON 先测量，超限结果提前返回。VMess JSON、内层 Base64 和外层订阅 Base64 逐层流式写入，预算内大输出精确预分配。Base64 空白处理使用有界单遍扫描 | JSON writer、sing-box/v2rayn 四并发、16 路空白 Base64、VMess 逐字节兼容 |
| P1-2 | 移除 OPTIONS /sub 对 managedDeleteReadGate 的成功登记 | 填充共享槽后，预检请求保持新客户端准入行为 |
| P1-3 | ProxyNode 使用字段与集合快速计费，保留 AnyTLS 私有选项及全局结构预算 | 10,000 节点、500,000 组成员、60,000 规则，Clash/sing-box/Surge 预算通过 |
| P1-4 | 只根据 stdout 判断交互模式，使用 SyscallConn 与终端 ioctl。仅在实际取消后执行进程组清理 | 非控制 PTY、pipe O_NONBLOCK、stdout pipe 加 stderr PTY 单次中断、历史孙进程回归 |
| P1-5 | 持有路径锁后先确定既有 DB 属主，再对齐锁文件。是否 chown 取决于文件实际 UID/GID | Linux root 中场景 A/B/C 的损坏、取消和成功恢复，共五个子场景 |
| P2-1 | 规则集缓存规范化后的规则及扫描成本，缓存重放累计扫描、条目、字节工作量，全注释缓存为空规则。迭代读取检查 ctx，INI 列表采用有界或迭代切分 | 1,024 次复用 3 MiB 注释与 URL-REGEX 列表、缓存扫描总量和历史多组规则/排序 |
| P2-2 | 对象和数组形态的实际 JSON 解码区域均计费，增加 decoded token 上限。跳过非数组节点区和非对象 DNS，未知 DNS 只保留存在标志 | 149,900 个对象的 outbounds/endpoints、200k DNS 键、dns 为数组/布尔/null/字符串 |
| P2-3 | 防爆扫描与精确单节点拒绝配合，保留 tag/name 和超出诊断样本后的拒绝名称。YAML 按下标隔离。direct 网络类型最多 16 项，源与跨源组预算覆盖原生选项 | sing-box 的 10 合法加 1 异常 ALPN/pin/header，Mihomo 块/流式 ALPN，101 个拒绝名称，55k network_type |
| P2-4 | 普通命令首次取消后恢复默认信号处理。backup/restore/upgrade/migrate-redis 提示清理，500 ms 后再次中断强制退出。临时配置显式 0644，资源工作目录及二进制 0755，rootless/userns 负样本选择非属主 UID | 命令子进程 SIGINT/SIGTERM、Linux UID 1001 加 umask 0077 的完整离线验证 |
| P2-5 | DNS hosts 实时与跨源预算，合并后仅保留 DialerSource 元数据。正则编译通过共享耗时预算，取消透传。渲染索引与循环检查取消，补齐 Mieru、fake-ip-filter 和 pin 边界 | hosts 16 MiB 早停、跨源 hosts、DNS group/规则集取消、Mieru 直接渲染、非 rule 模式 fake-ip-filter、全量历史回归 |

## 完整检查

以下命令全部通过，竞态构建中 19 个测试包通过，webui 包无独立测试。

```bash
go vet ./...
go vet ./scripts/testdata/redis-verify.go
go test -race -count=1 ./...
docker compose -f compose.yaml --env-file .env.example config --quiet
node scripts/browser-gate.mjs --self-test
python3 -I scripts/redis-gate.py --self-test
python3 -I -O scripts/testdata/test_redis_gate.py
bash scripts/verify-deployment-selftest.sh --static
umask 077
bash scripts/verify-resource-r53.sh
bash scripts/verify-resource-r52.sh
```

资源脚本交叉编译非 race 测试二进制。每个独立容器断言 `memory.max=1073741824`、`memory.swap.max=0`、`cpu.max=100000 100000`、`pids.max=256`，使用 UID 65532、只读根文件系统和离线网络。`GOMAXPROCS=4` 保留并发夹具的调度压力。所有资源结果使用默认 Go GC 与内存限制设置。Linux root 属主用例另用 UID 0 和文件所有权所需能力，在同样的内存、CPU 与 PID 限制下执行。

R53 共 28 个独立 cgroup，包含 27 个 UID 65532 用例和 1 个 Linux root 所有权用例。所有峰值均低于对应门限，`oom` 与 `oom_kill` 全为零。逐项结果见 [r53-resource-peaks.tsv](r53-resource-peaks.tsv)。

| 夹具 | memory.peak MiB | 门限 MiB |
| --- | --- | --- |
| 块标量订阅 | 29.87 | 100 |
| 块标量规则集 | 31.70 | 100 |
| 块标量两入口并发 | 33.78 | 100 |
| Surge DNS 4×4 并发 | 138.77 | 150 |
| ports 四并发 | 26.67 | 150 |
| ECH 四并发 | 48.66 | 150 |
| Base64 空白 16 路 | 131.79 | 150 |
| 对象形态 outbounds/endpoints | 18.70 | 32 |
| 200k DNS 键 | 25.47 | 32 |
| 6,000 peer × 4,000 DNS policy | 25.29 | 100 |
| JSON 流式 writer | 30.62 | 160 |
| sing-box 四并发 | 63.34 | 450 |
| v2rayn 四并发 | 286.44 | 350 |
| 10k 节点、500k 成员、60k 规则 | 52.35 | 150 |
| 规则集扫描与缓存 | 37.93 | 100 |

R47–R52 历史脚本完整通过四阶段，共 171 个独立 cgroup，最高峰值 187.30 MiB，所有 oom/oom_kill 为零。历史 SHA-256 兼容基线通过。

直接 Precheck 的六种 3.62 MiB 块标量变体耗时 1.99–2.07 ms，新增分配 16–32 B，满足 20 ms 与 8 MiB 门限。真实订阅入口 9.511292ms，规则集入口 2.599125ms，两入口叠加总耗时 8.611875ms。计时断言针对直接 Precheck，叠加记录包含抓取、编译入口与 goroutine 调度。

DAG 单节点与 500-proxy 共享遍历分别约 2.51 ms、3.43 ms。DNS policy 完整配置构造约 7.241125ms，新增分配约 6.99 MiB。1,024 次规则集复用中，注释列表约 0.09–0.10 ms 拒绝，URL-REGEX 约 17.88 ms 拒绝，单行大注释缓存重放约 0.11 ms。脚本对日志中的 20/50/100 ms 对应门限执行断言，race 构建用于功能与竞态验证。

## Linux 离线发行包

按 release 清单构造 tar.gz，解包后逐份核对四份验证脚本的内容和可执行位。Linux 控制器使用 UID 1001、umask 0077，目录实际位于 Linux 命名卷，发行目录无 go.mod/go.sum，PATH 无 Go。

`verify-deployment.sh` 与 `verify-deployment-selftest.sh` 完整通过，包含 0700 非属主拒绝和 0755 放行、443/8443、IPv4/IPv6、default_server、8192 B Location、64/112 KiB POST、128 KiB 边界、2 MiB 慢客户端，以及静态和运行时负样本。日志中的无效 Compose、无效 Nginx 指令和缺检查错误均来自预期拒绝样本。

Docker Desktop 的隔离控制器通过测试专用 curl 包装器进入对应 Nginx 网络命名空间，将已发布的合成端口映射为容器端口，原脚本继续验证 HTTP 状态、日志和耗时。systemd 单元由另一 Linux 容器中的真实 systemd-analyze 检查。此环境的 Docker 引擎为 rootful，真实 rootless/userns 引擎下的完整执行仍待复验。代码已按 SecurityOptions 为该分支选择非属主 UID。

## 香港上线核对

上线时同步宿主机 `deploy/nginx/subweb.conf` 与 `deploy/systemd/subweb.service`、`subweb-backup.service`、`subweb-backup-verify.service`，校验配置后重载 Nginx 并执行 `systemctl daemon-reload`。同时核对 `.env` 中 TRUSTED_PROXY_CIDR 单地址与 CUSTOM_BACKEND_ENABLED 策略。默认 1 GiB Compose 的 GOMEMLIMIT 768 MiB 覆盖方式沿用运维手册，资源验收采用默认设置。

生产宿主机配置同步、systemd 实际定时触发、真实备份恢复和长期稳态容量属于上线验收项。本轮证据来自本地隔离环境。

一次与全量 race、交叉构建及离线发布验证并行的运行中，DAG 单节点墙钟耗时为 25.59 ms，触发 20 ms 门限。最终资源验收独立于这些 CPU 密集检查执行，两份资源脚本按顺序完整通过。该记录保留了共享测试主机负载对毫秒级墙钟门限的影响。

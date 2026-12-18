# R52 修复与验收记录

本轮按 `FIX-PLAN-v1.0.0-audit-r52.md` 的四个阶段实施。起点为本地 `main` 的 `0679390`，修复在 `codex/r52-audit-fixes` 完成。使用 clean 开发目录，保留旧 checkout。本轮未推送、发布镜像或连接香港生产服务。

## 问题与实现映射

| 问题 | 实现 | 主要验证 |
| --- | --- | --- |
| P0-1 | sing-box 使用确定性 json/v2 流式输出，优先保留 writer 错误。直接计数节点字符串，纳入私有 sing-box 与 AnyTLS 参数。所有源合计最多 16 MiB 字符串 | 精确 16,089 B 纯内联、远程 130.7 KiB、14 MiB URI 节点、JSON 流式与标量零分配测试 |
| P0-2 | 有界列表切分，DialerGroups 最多 1,024 组、50,000 成员和 4 MiB，跨源累计计费。证书公钥指纹最多 32 项，其余列表和 SSR/经典规则切分预先限额 | 73,752 B DialerGroups 与 3.62 MiB 证书指纹夹具，各覆盖 1/4 并发 |
| P0-3 | 名称消歧保存下一个编号、复用大写名称、预分配映射，在节点、组成员和规则循环响应取消 | 三个文本目标各 10,000 个碰撞节点，唯一性、分配、耗时、预取消和历史 SHA-256 |
| P0-4 | 实际解码区域最多 35,000 容器，深度最多 64。大 JSON 单槽门控，DNS 使用字段投影。VMess JSON 单独限制 64 KiB、64 容器、512 token 和 8 层 | dns/outbounds/endpoints 各 149k map、VMess junk、门控取消与合法 60k route |
| P0-5 | fake-ip 正则先限制 4,096 B，每次校验最多 2,048 条，循环响应取消 | 3.43 MiB 长模式、完整转换路径、正常短模式、总数限制 |
| P0-6 | 单节点 AllowedIPs 合计最多 1,024，HTTP header 值合计最多 256。节点集合合计最多 200,000 项，包含嵌套 extra 和私有参数。渲染反射节点最多 2,000,000 | 56 个 WireGuard 节点乘数夹具、嵌套集合回归、合法最大计划 |
| P1-1 | Nginx 验证目录 0755，使用 root 属主的只读 0755 tmpfs 临时目录与最小能力，支持 ssl 后续参数。根 master 仅保留 NET_BIND_SERVICE，隔离网络命名空间显式将非特权端口起点设为 1024 | Linux 元数据 0700 负样本与 0755 正样本，UID 1001 完整发行包验证与 default_server |
| P1-2 | TTY 向独立进程组发送一次 SIGINT，管道模式通知包装进程一次，取消返回后清理剩余进程组。维护清理期间继续处理信号 | 真实孙进程 pipe/TTY/忽略中断，真实 Docker Compose PTY 事件观察 |
| P1-3 | Surge/Loon 单遍输出并记录成功节点，QuanX 用轻量支持判定，列表模式直接输出 | 4 并发引号密码夹具与 5,000 节点文本哈希 |
| P1-4 | YAML 两遍均预先计算 merge 工作量，最多 50,000 次键贡献，构建复制循环检查取消 | 50×50k 与 59×150k 无 alias 内联 merge，复杂度错误、时间和分配门限 |
| P2-1 | 两条进程生命周期输入命令使用有界分块读取适配器，主读取可立即返回取消 | 真实 os.Pipe、race、编译后二进制的阻塞 fd 0 与单次 SIGINT |
| P2-2 | Convert/Inspect 共用保留取消错误的渲染入口，节点字段限制映射到 422 config_invalid。标准 YAML 编码优先返回 sticky writer 错误 | 渲染阶段取消分类、字段错误分类、少量 DOM 节点超输出上限 |
| P2-3 | 获取路径锁后立即继承父目录属主，发现现有数据库后沿用数据库属主 | Linux root 隔离容器中的无效快照、取消、现有/缺失数据库恢复 |
| P2-4 | 先提取并验证 hosts，再克隆其余 DNS 字段。hosts 最多 4 MiB，policy 计入原始 resolver。列表模式释放原生 DNS 副本 | 非 map hosts、超字节 hosts、preserve+list 与既有 DNS/Inspect |
| P2-5 | 三类节点构造完成后校验，Mihomo AST 隔离超限节点，非 UTF-8 名称按单节点拒绝 | 每类 10 条合法节点加 1 条异常节点，检查合法节点保留 |
| P2-6 | 精确读取 oneoff 标签，非 alias YAML 容器调整至 35,000，删除重叠读槽，成功持有者操作登记近期成功，评估 Go 软内存限制并勘误 R51 | 跨 /64 的 IPv6 /48 配额、独立 owner/admin、5,000 复杂节点、Compose 和文档 |

## 测试口径

资源验收由 `scripts/verify-resource-r52.sh` 交叉编译测试二进制，按夹具分别创建 Linux cgroup。每个容器使用 UID 65532、只读根文件系统、无网络、无额外能力，并断言 1 GiB 内存、零 swap、1 CPU 和 256 PID。输出同时检查 `memory.peak`、`oom=0` 与 `oom_kill=0`。单项更严格的 150/200 MiB 门限单独执行。空选择器会失败。

脚本保留 R47–R51 的历史用例，并补跑此前未被显式选择器覆盖的历史测试。大攻击夹具的子测试保持独立 cgroup。Linux root 专用所有权测试会在 UID 65532 资源门禁中跳过，另在只读、无网络、仅有 CHOWN/DAC_OVERRIDE 的合成环境实跑。

名称测试在非 race 主机上使用 50 ms、容器使用附录的 100 ms，分配均限 32 MiB。race 构建用于正确性检查，耗时允许插桩开销，JSON 内存分配断言也单独容纳 race 下禁用缓冲池的开销。资源门限始终在非 race 二进制中测量。

直接 JSON/YAML writer 测试用于核对输出截断和错误身份。它们可使用超出正常输入预算的合成值。json/v2 会为单个字符串转义保留临时空间，实际转换仍依靠源大小、节点字符串、集合和输出预算共同限制内存。后台阻塞 fd 0 读取线程可能存活到进程退出，该适配器仅用于两条进程生命周期 CLI 命令。

## 离线发行包与 Linux 权限

按 release 工作流的实际清单构造并解包发行包，校验四份脚本的可执行位与内容一致。解包目录无 go.mod/go.sum，验证环境 PATH 中无 Go。控制器为 UID 1001，文件实际位于 Docker Linux 命名卷，避免 macOS VirtioFS 的 UID 映射掩盖权限问题。

两份完整验证脚本覆盖默认 443、8443、IPv4/IPv6、ssl default_server 和静态/运行时负样本。Nginx 在只读临时目录下完整处理 8,192 B Location、64/112 KiB POST、128 KiB 边界和 2 MiB 慢客户端响应。

隔离控制器使用 Docker CLI、GNU awk、curl 和 OpenSSL。Docker Desktop 控制器无法直接访问测试宿主机的回环映射，测试专用 curl 包装器进入对应 Nginx 网络命名空间并转换测试端口，所有 HTTP 内容、状态、日志与慢客户端断言仍由原脚本执行。此包装器未进入仓库或发行包。systemd-analyze 使用另一隔离 Linux 容器中的真实分析器，不启动 systemd PID 1 或定时器。

## 运维决定与边界

Compose 未固定 GOMEMLIMIT。可变 SUBWEB_MEM_LIMIT 需要不同软限制，运维手册提供默认 1 GiB 配置下可选的 768 MiB 覆盖文件。Go 软限制不覆盖全部 RSS，无法取代硬内存门限。本轮容器资源结果未使用额外 GOMEMLIMIT。

无前端源代码改动，未重跑 npm 安装或前端构建。浏览器门禁 self-test 另行执行。未进行生产发布、真实备份恢复、长期稳态负载或漏洞扫描，也未将短时资源实验表述为生产容量保证。

香港上线前必须同步宿主机 Nginx 与 subweb、backup、backup-verify 三个 systemd 服务单元，分别校验并重载 Nginx、执行 systemctl daemon-reload。另核对 TRUSTED_PROXY_CIDR 单地址与 CUSTOM_BACKEND_ENABLED 策略。仅更新镜像无法应用宿主机模板修改。

## 最终边界复核

完整复跑曾在 VMess 四并发夹具观察到 155.46 MiB，超过该项 150 MiB 门限。问题是先分配 Base64 解码结果再检查 64 KiB。本轮将编码长度检查移到解码之前，并保留普通 URI 与空白兼容路径。专门回归从约 2.4 MiB 分配降为零分配，最终结果以资源矩阵为准。

另补充 DNS 顶层 client_subnet 的省略告警回归。实际 Go 1.27.5 的 json/v2 使用 embed 标签表示嵌入回退，按安装工具链文档和独立解码实验核对后采用该标签。未知 DNS 值保留为原始 JSON，避免解码为通用对象树，同时维持既有省略诊断。

阻塞 stdin 验证先预热可执行文件，再保持 OS 管道打开并等待一秒，确认子进程仍阻塞，然后发送单次 SIGINT。冷启动尚未注册信号处理时发送中断，不能作为阻塞读取取消的验收证据。


合法最大计划的 Clash、sing-box、Surge 分别放入独立 cgroup，保持每次转换的格式与峰值一一对应。三种格式连续放入同一 Go 测试进程时曾观察到 309.70 MiB，包含前一轮尚未回收的堆内存。该混合测量超出 250 MiB，不计为通过记录。原始三格式完整功能用例仍由全量 race 测试运行，本轮不承诺多格式连续请求或长期运行的 RSS 始终低于 250 MiB。


Nginx 验证器使用 root master 与 NET_BIND_SERVICE，避免非 root 进程在部分 Docker 配置中无法取得有效绑定能力。临时路径改为 root 属主、0755、只读 tmpfs，避免对宿主 UID 1001 的只读 bind 目录尝试 chown。两种目录都禁止临时写入，负样本仍校验真实失败。端口起点 1024 只设置在测试网络命名空间中，未修改宿主机或生产 sysctl。

只读 tmpfs 的模式保留属主 rwx 位，避免 Nginx 初始化阶段对只读挂载执行 chmod。实际写入仍由只读文件系统拒绝。



## 验收结果

- Go 1.27.5 的 `go vet ./...` 与 `go test -race -count=1 ./...` 通过，19 个测试包通过，无数据竞争。webui 包无独立测试。
- Linux amd64/arm64 二进制交叉构建通过，Compose 示例规范化和浏览器门禁 self-test 通过。
- UID 1001 的两份完整离线发行包验证通过，包含 Linux 真实属主的 0700 失败与 0755 成功、default_server、IPv4/IPv6 及全部静态/运行时负样本。
- 本轮没有运行前端 npm 流水线，没有执行生产操作。

资源矩阵共 171 个独立 cgroup，所有记录均低于各自门限，全部 oom/oom_kill 为零。最高峰值 237.32 MiB，来自 `engine/renderer ^TestR52JSONStreaming$`。完整逐项记录见 [r52-resource-peaks.tsv](r52-resource-peaks.tsv)。root 所有权用例的跳过行已单独标注，其真实 Linux root 实跑结果另列于运行记录。

| 夹具 | memory.peak MiB | 门限 MiB |
| --- | --- | --- |
| 纯内联 1 并发 | 35.00 | 150 |
| 纯内联 4 并发 | 79.29 | 250 |
| 远程 1 并发 | 33.23 | 150 |
| 远程 4 并发 | 42.01 | 250 |
| v2rayn 四并发 | 52.29 | 200 |
| VMess junk 四并发 | 104.78 | 150 |
| WireGuard 乘数 | 97.77 | 150 |
| 长 fake-ip 正则完整转换 | 46.25 | 250 |
| JSON 流式 writer | 237.32 | 250 |
| Clash 合法满配 | 200.86 | 250 |
| sing-box 合法满配 | 144.00 | 250 |
| Surge 合法满配 | 79.80 | 250 |

三种文本目标的主机碰撞测试耗时约 20.7–21.5 ms，分配约 25.4 MiB。容器对应记录如下。

- `resource_r52_test.go:83: elapsed=21.903709ms allocated=26657552`
- `resource_r52_test.go:83: elapsed=22.588041ms allocated=26657536`
- `resource_r52_test.go:83: elapsed=51.904708ms allocated=26657520`

真实 Docker Compose 的 PTY 测试在启动一秒后取消，总耗时约 1.052 秒，取消后约 52 ms 退出，未发现残留观察进程。真实阻塞 stdin 的两条命令均以取消错误退出，均在 200 ms 内完成，具体耗时见运行记录。Linux root 所有权用例覆盖早期错误与取消，并保留 R51 的现有数据库属主验证。

资源验收命令如下。

```bash
bash scripts/verify-resource-r52.sh
```

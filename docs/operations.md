# 运维手册

[日常检查](#日常检查) · [备份与恢复](#备份与恢复) · [升级与回退](#升级与回退) · [容量规划](#内存与磁盘用量) · [修改配置](#更新现有配置) · [排障](#常见故障排查)

下列容器命令从安装目录运行。先核对目录、Compose 项目名、数据卷和 Docker 上下文，使用能读取部署配置并管理该项目的账号。若按[部署指南](deployment.md)以 root 安装，请在相应权限下执行。不要为了方便放宽 `.env` 的 `0600` 权限。

## 日常检查

```bash
cd /opt/subweb
./subweb version
./subweb status
./subweb doctor
./subweb verify
./subweb logs --tail=100
```

| 命令 | 检查对象 | 通过标准 |
| --- | --- | --- |
| `version` | 当前目录的 CLI | 版本符合维护计划。容器镜像另由 `verify` 核对 |
| `status` | Compose 服务 | 预期的单个实例处于运行状态，无持续重启 |
| `doctor` | Docker、Compose v2、环境文件与模板 | 运行时另查 `/readyz`。服务停止时也可能成功，须阅读提示 |
| `verify` | 运行实例、镜像引用、回环探针 | 仅一个运行实例，镜像等于 `SUBWEB_IMAGE`，探针通过。反代场景还须确认无受信代理警告 |
| `logs --tail=100` | 最近的运行日志 | 关注重复错误和重启。持续观察可用 `logs -f --tail=100` |

### 回环与外部入口

从宿主机访问默认回环端口时传入实际域名。不要用跳过 TLS 校验的请求作为公网验收依据。

```bash
curl -fsS --noproxy '*' -H 'Host: sub.example.com' http://127.0.0.1:18080/healthz
curl -fsS --noproxy '*' -H 'Host: sub.example.com' http://127.0.0.1:18080/readyz
```

第一条应输出 `ok`，第二条应输出 `ready`。启用数据库后，就绪检查会检查存储可用性。若回环正常而公网失败，按域名解析、证书、代理监听和上游端口的顺序排查。直接运行二进制时，用与服务相同的进程环境执行 `./subweb healthcheck`。

**不要在工单里粘贴完整日志或链接。** 记录时间、状态码、固定路由名和脱敏错误类别。订阅 URL、二维码、访问令牌、数据库、快照、`.env` 以及可能展开环境变量的 `docker compose config` 输出都应保密。仅检查语法时使用 `config --quiet`。

## 备份与恢复

纯转换站点同时关闭短链和托管时不会创建业务库。开启其中任意一项后，数据库、部署配置、镜像摘要和证书需要分别保护。数据库快照不含 `.env`、反代配置或镜像。

### 选择目标并备份

| 场景 | 如何选择 |
| --- | --- |
| 正式 Compose 安装 | 在包含 `compose.yaml` 和 `.env` 的项目目录中，明确使用 `--target container` |
| 独立 Go 服务 | 使用 `--target local --data-dir /绝对路径`，指向包含 `subweb.db` 的目录 |
| 未指定目标 | `backup`、`restore` 和 `migrate-redis` 在没有 `--data-dir` 且存在上述两个文件时优先选容器。找不到项目时需要显式本地目标、数据目录或非默认的 `DATA_DIR` |

建议在升级前另做一次备份，并将完整文件对复制到受保护的异机存储。以下命令会按保留策略清理旧的自动快照，想暂停自动清理时使用 `--retention 0`。

```bash
./subweb backup --target container --retention 14
./subweb verify-backup --dir /opt/subweb/backups
```

容器备份先查询指定项目的服务状态。单个服务运行时由 `docker compose exec` 读取在线快照。服务停止、仅创建或已移除但数据卷保留时，使用本机已有的固定摘要镜像和同一数据卷启动一次性备份容器，不拉取镜像、不启动依赖，结束后服务仍保持停止。若状态查询失败、处于重启或暂停中、发现多个实例或快照流中断，备份命令会报错并停止生成快照。核实服务状态与镜像后再重试。备份完成后运行 `./subweb verify-backup` 核对快照和 `.sha256`。

本地 bbolt 数据库使用 `./subweb backup --target local --data-dir /path/to/data`。省略 `--output` 会在当前工作目录的 `backups/` 下自动生成 UTC 时间戳文件。指定 `--output` 需要绝对路径。手动恢复自定义名称的快照时使用 `restore --input`，保留配套的 `.sha256` 文件。`--data-dir` 不能与 `--target container` 同用。`--retention` 默认为 14，设为 0 会关闭保留清理，负数无效。

### 恢复前先演练

**恢复会替换目标数据库。** 先停止对目标的业务写入并单独保存当前状态，核对待恢复文件和配套的同名 `.db.sha256`。检查目标磁盘和暂存目录空间。日期较早的快照可能丢失之后创建的记录，也可能重新引入已撤销的访问地址。

在不接收真实请求的独立目录中恢复。将示例文件名改成实际备份的绝对路径。用新的私有目录，避免碰到现有数据库。

```bash
snapshot=/opt/subweb/backups/subweb-data-20261211T031500Z.db
restore_dir=$(mktemp -d) &&
  ./subweb restore --target local --data-dir "$restore_dir" --input "$snapshot"
```

恢复命令校验输入副本的摘要与数据库结构。用独立的回环端口和已知的合成短链验证状态码、目标与绝对到期时间。检查 302 时不要自动跟随跳转。演练目录包含完整业务数据，按备份相同的权限和保留策略管理。

### 恢复正式实例

1. 确认回退备份已保存在本次恢复范围外，核实维护窗口和镜像可用性。容器模式不会为数据写入临时拉取镜像。
2. 在正确项目目录执行 `./subweb restore --target container --input "$snapshot"`。运行中的服务会暂时停止，通过一次性容器将快照写入数据卷，随后尝试重新启动。运行中和持续重启中的实例均先停止，写入后尝试恢复运行。暂停中的实例先停止，维护结束后保持停止，操作员核查后再决定启动。原先停止、仅创建、已退出或已移除的服务不会自动启动。独立模式须先停止 `subweb serve`，释放数据库锁再恢复。
3. 检查命令退出码和启动状态。如果原服务已停止且现在需要启动，使用 `./subweb up --no-pull`。运行 `./subweb verify`，复核已知链接、绝对到期时间和托管状态，确认后再切流量。
4. 若报错，分辨失败发生在校验、写入还是重启。重启失败时数据可能已经写入，不要盲目重复覆盖。

### 保留策略与中断排障

自动保留和 `verify-backup` 按文件名 `subweb-data-YYYYMMDDTHHMMSSZ.db` 中的 UTC 时间戳从新到旧选择，不参考文件修改时间。手动指定的名称若符合该格式也参与保留。其余名称和时间戳不合法的文件不参与验证和自动清理。

| 遇到的情况 | 如何处理 |
| --- | --- |
| 只有空目录或 `.subweb-backup.lock` | 程序在读取源库前创建输出目录并获取锁。检查源库、命令退出码和快照文件对。命令结束时释放锁，锁文件可保留 |
| 一份快照缺少校验和 | `verify-backup` 会报告缺失并继续校验上一份完整快照。启用保留策略时，备份程序会把不完整的快照移到 `.subweb-incomplete-backup-*` 目录，不计入完整备份份数 |
| 已有隔离目录又发现缺少校验和的快照，或有多份不完整快照 | 自动保留最多建立一个隔离目录。备份会在发布新快照前停止并报告路径。先核对并另存需要恢复的文件和隔离目录，再重试 |
| 校验或恢复时报空间不足 | 宿主机临时目录须能暂存一份完整快照。另查目标数据库和备份目录所在磁盘 |

备份发布的独占锁与 `verify-backup` 的共享锁均可中断，冲突时每 25 ms 重试，最多等待 45 秒。`verify-backup` 对已有的 `.subweb-backup.lock` 加共享锁，等待正在发布的快照和校验和写完。若中断时已发布两个文件，仍有同摘要的 `.subweb-pending.sha256`，使用相同输出路径重试会先核验快照，成功后完成发布并清理临时校验和。

### 维护模式的边界

容器备份、恢复与 Redis 迁移仍要求 `.env` 为受保护文件，并校验不可变 `SUBWEB_IMAGE`、Compose 项目名和固定 `compose.yaml`。这些维护入口不再被旧版宽 `TRUSTED_PROXY_CIDR` 等无关运行参数阻塞。正常启动、升级、`doctor` 和 `verify` 继续完整校验运行配置，恢复数据后仍需修正旧设置再启动。

恢复或迁移被 SIGINT / SIGTERM 取消时，先以独立超时清理有唯一名称的一次性写容器，确认退出后才恢复原先运行的服务。清理失败时保持服务停止并报错，避免数据库并发写入。交互终端下外部命令的独立进程组收到 SIGINT，管道模式仅通知 Docker 包装进程，由其向 Compose 转发一次。10 秒后仍未退出会强制终止，并清理剩余子进程。维护清理期间再次收到 SIGINT 或 SIGTERM，若距首次已过 500 ms，CLI 会强制退出。检查 CLI 退出码，取消可能发生在数据已经替换之后。

本地备份、恢复、校验及迁移在复制和数据库事务中响应取消，清理本次暂存的明文数据库。已有目标数据库的 UID/GID 会尽力保留，权限不足时无法保证跨 UID 恢复后的服务可访问性。启用 `PrivateTmp=yes` 的独立 systemd 服务与宿主 CLI 不共享 `/tmp`，本地热备应在可访问同一 socket 的命名空间及兼容 UID 下执行。否则先停止服务并离线维护。

Redis 7 的 `PEXPIRETIME` 与显式导入时间保持精确比较。旧 Redis 的 `EVAL` 估算过期时间会携带估算标记，仅对相同 code、相同 URL、均为正过期时间且相差不超过 2 ms 的记录视为幂等，保留库中原有到期时间。

## 升级与回退

**v1.0.0 审计修复升级清单**　升级已有站点前，逐项核对实际配置。仓库模板通过检查不能证明宿主机已同步。

1. 按[反向代理与端口](deployment.md#反向代理与端口)确认容器看到的代理来源，特别是 Docker bridge 的实际网关。`TRUSTED_PROXY_CIDR` 仅接受空值或单个地址，IPv4 用 `/32`，IPv6 和 `::ffff:` 映射地址用 `/128`。例如实际对端是 `172.18.0.1` 时填 `172.18.0.1/32`。旧的 `/8`、`/16`、`/24` 等网段会导致 `init`、`upgrade`、`doctor` 和 `verify` 校验失败。留空会忽略转发头，后方用户可能共用限流额度。
2. 宿主机 Nginx 的 `client_max_body_size` 模板已从 `8m` 收紧为 `128k`。默认查询串上限 16,384 字节，托管 JSON 最多 112 KiB。若提高 `CONVERSION_MAX_REQUEST_BYTES`，请调整 `large_client_header_buffers`，使单个缓冲区能容纳完整请求行（含路径和 HTTP 版本），并将 `client_max_body_size` 与 `client_body_buffer_size` 同步设为至少 `16 KiB + 6 × 查询串上限`。否则托管创建或轮换可能在到达应用前收到 HTTP 413。
3. 重新执行 `init --turnstile=true` 时，即使短链关闭，也需有一对匹配的 Turnstile 密钥。确认可复用已保存的配置，或用 `--turnstile-site-key` 和 `--turnstile-secret-stdin` 同时提供新值，通过受保护的标准输入传入服务端密钥。缺少任一项会终止初始化。

### 香港线上宿主机配置同步

R50、R51 与 R52 的镜像升级须配套同步宿主机 Nginx 配置与三个 systemd 服务单元。`upgrade` 不会替换宿主机模板，仅更新镜像无法应用这些修复。保留当前站点域名、证书、上游端口及本机安装路径，对照新发行包合并配置。

- 将 `deploy/nginx/subweb.conf` 的改动同步到宿主机已启用的 Subweb Nginx 配置。确认 `keepalive_timeout 50s`、`client_body_buffer_size 128k`、`proxy_buffer_size 24k`、`proxy_buffering on`、`proxy_max_temp_file_size 0`、`proxy_buffers 64 128k`、`proxy_busy_buffers_size 256k` 均已生效。随后执行 `nginx -t && systemctl reload nginx`。
- 同步 `deploy/systemd/subweb.service`、`deploy/systemd/subweb-backup.service` 和 `deploy/systemd/subweb-backup-verify.service` 到宿主机对应的 `/etc/systemd/system/` 路径，保留本机安装路径。三个单元均须设置 `KillMode=mixed`。备份单元还须保留 `Requires=docker.service` 与 `After=docker.service subweb.service`。执行 `systemctl daemon-reload`，核对服务和 timer 状态。
- 核对 `TRUSTED_PROXY_CIDR` 为实际代理单地址。公开站点不需要自定义后端时，可设 `CUSTOM_BACKEND_ENABLED=false`。该功能继续保持兼容默认值 `true`。
- 使用合成数据验证长目标短链的 302、托管写入、备份与 `verify-backup`。上线验收和生产变更需另行授权，本轮代码验收未连接或修改香港线上服务。

R51 为 CLI 子进程设置独立进程组，取消时仅发送一次 SIGINT。容器写库和离线备份使用可识别的临时容器名，取消后在独立的 30 秒清理窗口内处理自动删除竞态。删除返回 409 时短暂等待重试，确认临时容器已消失后才重启服务。清理失败或发现 Compose oneoff、多个服务容器、未知状态时停止写库并明确报错。请按错误提示人工核对容器，避免未经确认就启动另一写库进程。

本地恢复优先沿用现有数据库的 UID/GID，数据库缺失时使用父目录属主，并同步处理锁文件。在不支持 chown 的文件系统或 user namespace 中，部分权限错误会容错处理。恢复后仍须用实际服务 UID 验证数据库和锁文件可读写，再启动服务。

Nginx 纯内存响应缓冲每请求最多约 8 MiB。超过缓冲的响应仍可能受到慢客户端背压，调高订阅规模或并发时需另做容量验收。`error_log crit` 继续保留，4xx/5xx 由不含请求行的专用失败日志诊断，避免订阅凭据写入错误日志。

先确认目标版本的发行清单，保存当前 CLI、模板、受保护的 `.env` 和原镜像摘要。启用存储时还要完成上面的备份验证。维护窗口结束前保留旧镜像。

`upgrade` 每次只能选择 `--version`、`--image` 和 `--images-env` 中的一项。`--version` 解析 GHCR 发布标签的摘要。标签限 1 至 128 个 ASCII 字符，首字符为字母、数字或下划线，后续还可使用点和连字符。`--image` 接受固定摘要的镜像引用，`--images-env` 从指定文件读取 `SUBWEB_IMAGE`。

以下示例使用已校验的新发行包中的 `deploy/images.env`。在原部署目录执行，用新包的实际路径替换示例。

```bash
./subweb doctor &&
  ./subweb upgrade --images-env /opt/subweb-next/deploy/images.env &&
  ./subweb verify
```

- `upgrade` 校验临时配置并拉取目标镜像，再更新 `.env` 中生效的 `SUBWEB_IMAGE`，等待 Compose 启动。它不会替换宿主机的 CLI、模板、证书或 systemd 单元。版本有配套改动时先阅读版本说明并对照更新。
- 启动失败时程序尝试恢复原配置并用本机已有旧镜像拉起服务。请检查最终状态，尤其是提示 `rollback also failed` 时。启动成功后的独立 `verify` 或业务检查失败不会触发该回退。
- 手动回退前先确认新旧版本的数据格式兼容。可用原发行包的摘要重新执行 `upgrade --images-env`，该命令仍会尝试拉取镜像。无法联网时，核对本机旧镜像与保留配置，恢复匹配的配置后执行 `up --no-pull` 和 `verify`。镜像回退不恢复历史数据。

## 内存与磁盘用量

`compose.yaml` 和 `compose.dev.yaml` 均默认限制每个 Subweb 容器使用 1 GiB 内存、1 个 CPU 的算力和 256 个 PID（含线程），`/tmp` 为最大 64 MiB 的内存文件系统。转换和托管刷新共用 4 个并发槽位。独立运行二进制时默认仍为 8。

可在部署目录的 `.env` 中用 `SUBWEB_MEM_LIMIT`、`SUBWEB_CPUS`、`CONVERSION_MAX_CONCURRENCY` 覆盖默认值，前两项仅用于 Compose。变量留空时使用模板默认值。升级前请检查已有配置，显式设置的总并发仍然生效，`CONVERSION_MAX_CONCURRENCY_PER_IP` 不能超过总并发。例如原来只设置单来源上限为 5，升级时应调低至 4 或以下，或在核实资源余量后显式设置足够的总并发。

R52 评估后保留 Compose 的可变硬内存上限，未固定 `GOMEMLIMIT`。Go 的软限制主要约束运行时管理的内存，无法覆盖全部进程 RSS 或取代容器硬限制。固定 768 MiB 也不适用于所有 `SUBWEB_MEM_LIMIT` 配置。

对于默认 1 GiB 容器，可按实际负载试用 768 MiB 软限制。在独立的 Compose 覆盖文件中显式传入，并为应用缓存、bbolt 映射、线程栈和容器临时文件留出余量。下面的可选配置不会由项目 `.env` 自动透传。

```yaml
# compose.memory.yaml
services:
  subweb:
    environment:
      GOMEMLIMIT: "768MiB"
```

将该文件加入实际 Compose 命令的 `-f` 参数，先运行 `config --quiet`，再按既有维护流程重建容器。调整时同时观察 GC CPU、延迟、`memory.peak` 和 OOM 计数。调低限制可能增加 GC 工作量。

历史测试中，8 路并发处理 4 MiB 请求时峰值约 1 GB。内存还受到规则展开、缓存、数据库映射和临时文件的影响。并发减半不保证内存峰值减半。按实际订阅规模观察 `docker stats`、重启次数和内存不足终止记录，再调整并发和内存上限。配置变更在容器重建后生效。

容器标准输出和标准错误使用 `json-file`。单文件约 10 MiB 时轮转，最多保留 5 个文件，每个容器的日志预算约 50 MiB。按历史每秒 100 次请求约 1.3–1.7 GB/日估算，日志可能仅覆盖最近约 45–60 分钟。另需为 bbolt 数据卷、备份、镜像和反向代理日志预留空间。轮转不会限制这些文件的增长。

建议同时记录容器内存、重启次数、`OOMKilled`、数据卷与备份目录的可用空间。一次采样无法反映短时峰值，计划恢复前还要为宿主机临时副本和目标数据库预留空间。

## 更新现有配置

`init --rotate-secrets` 会为已启用功能生成新密钥，同时删除已禁用短链和托管功能的休眠密钥。未请求轮换时，合法的休眠值可以保留，非法的休眠管理令牌会清理。

应用启动时拒绝全零的 `IP_HASH_SECRET` 或 `MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN`。从 `.env.example` 初始化时，请先指定有效镜像并运行 `subweb init`。对已开启的服务，`init` 会将全零占位值替换为独立随机值，保留已有的有效值。未启用的服务不写入全零占位值。原来使用占位值的托管服务需要同步更新管理端配置。

首次非交互式运行 `./subweb init` 时需要指定 `--app-domain` 和 `--api-domain`，两个域名必须不同。已有 `.env` 时，省略的域名沿用原值，显式传入空域名会导致校验失败。修改 API 域名后，省略 `--api-url` 会使用新域名的默认 HTTPS 地址。

`./subweb init --interactive` 会先读取现有设置，优先采用显式命令行参数作为提问默认值。直接回车保留显示的值，最后输入 `yes` 才会写入。Turnstile 站点密钥未变且已有有效的配套密钥时，程序直接复用它，既不会回显，也无需再次输入。等待回答时不持有文件锁。若这段时间内 `.env` 有变动，程序会停止写入，请核对最新设置后重新运行。

初始化时，三个域名均去除首尾空白并转换为小写，已有短链有效期的首尾空白也会去除。`--port` 只接受 1 至 65535，传入 0 会报错。启用短链时，`--short-domain ""` 会报错，省略参数则沿用已有域名。可使用 `./subweb down --help` 等查看帮助，不会执行相应的服务操作。

宿主机反代模式下，`doctor` 和 `verify` 的 `TRUSTED_PROXY_CIDR` 警告表示无法确认运行中的服务信任回环探测连接。检查实际来源及服务版本，按[部署指南](deployment.md#1-全新单容器部署)更新单地址 CIDR、重建并复验。未启动时 `doctor` 只执行静态检查。

例如，`./subweb init --port 24000` 只调整现有配置的回环映射端口。`init` 会重写 `.env`，不会重启运行中的容器。先确认反向代理的上游端口和维护窗口，本机已有对应镜像时再运行 `./subweb up --no-pull`、`./subweb verify` 并检查反向代理。

非交互式重复运行 `subweb init` 时，省略短链、Turnstile、托管订阅及托管快照开关会保留现有设置。四项开关在 `.env` 中均接受 `true` / `false`（大小写不限）及 `1` / `0`。传入相应的 `--short-links=false`、`--turnstile=false`、`--managed=false` 或 `--managed-snapshots=false` 可以显式关闭。短链关闭期间显式传入 `--turnstile=true` 或 `--turnstile=false` 会保存偏好，下次启用短链时生效。启用 Turnstile 时需提供配套密钥。API 域名未改变时也会保留现有的 `API_URL`，可使用 `--api-url` 显式设置。

### 停止与重启

`up` 默认拉取镜像，`up --no-pull` 只用本机已有镜像。`down` 会停止并移除本项目容器和网络。CLI 使用 `--remove-orphans`，不要和旧版或开发环境共用项目名。保留命名数据卷，切勿将删除卷作为重启方式。

`init` 等待输入时可用 SIGINT 或 SIGTERM 退出。`serve`、`up`、`logs`、`verify-backup` 等可取消命令在首次收到信号时开始退出，后续信号可强制终止。

`upgrade`、`backup`、`restore` 和 `migrate-redis` 收到首次信号会提示正在清理或回滚。间隔至少 500 ms 后再次发送 SIGINT 或 SIGTERM 可强制退出，可能中止清理。强制退出后应先核查服务和一次性维护容器，再继续操作。

服务收到停止信号后，启动过程中也会检查取消状态。热备连接每次成功读写后刷新 30 秒空闲超时，总时长最多 10 分钟。停止时拒绝新备份，给予在途快照 5 秒退出窗口，随后关闭连接唤醒剩余读写。HTTP 服务默认最多等待 50 秒让在途请求完成。调高抓取超时会相应延长等待时间，上限为 85 秒。之后服务会取消剩余请求并关闭 HTTP 连接。Compose 的停止宽限期为 90 秒，systemd 的停止超时为 105 秒。

## 常见故障排查

### 页面和反向代理

- **首页 404**。确认在 Go 编译前执行过 `npm run build`，并将生成的 `frontend.1.zip` 嵌入当前二进制。仅有零字节的 `frontend.0.zip` 无法提供工作台。开发版本会打印警告，带非 `dev` 版本标记的发布构建会拒绝以缺失页面的状态启动。
- **403 `origin_not_allowed`**。核对浏览器实际来源和 `APP_ORIGIN` 的协议、域名与非标准端口。检查代理是否把请求送到了正确的入口。
- 收到 **`421 Misdirected Request`** 时，检查宿主机反代是否透传原始 `Host` 头，以及域名是否匹配已启用的 `APP_DOMAIN`、`API_DOMAIN` 或 `SHORT_DOMAIN`。

#### 在宿主机排查 Nginx

`/var/log/nginx/subweb-http-failures.log` 记录 4xx/5xx 状态、固定路由类别和耗时，不记录请求路径、查询串、来源 IP 或请求头。`subweb-error.log` 使用 `crit`，避免常规上游错误把含订阅凭据的请求行写入日志，因此通常查不到 502/504 的具体原因。

短链请求若被记为 `route=other`，请检查 `$subweb_route` 中两条正则是否已替换成实际短链域名并转义点号。

先用 `./subweb status`、`./subweb verify` 和 `docker compose logs --tail=100 subweb` 排查容器及回环端口，如果请求在连接后端前就失败，容器不会有对应请求日志。TLS 握手早于 HTTP 日志，应单独检查证书和握手。

### 转换和远程订阅

- **`403 dns_non_public`** 表示来源域名的 DNS 结果没有可用的公网单播地址。混合结果中的内网和保留地址会被过滤，实际连接仅使用已验证的公网地址。
- **`403 url_not_allowed`** 表示上游订阅链接不符合公网 HTTPS 与 443 端口的地址规则。
- **`upstream_http_error`** 适用于上游 HTTP 响应异常。上游返回 401、403 或 404 时，转换接口返回 400。除单独处理的重定向外，其余非 2xx、206 或带有 `Content-Range` 的部分响应返回 502。
- **客户端直连拉取** 适用于订阅源限制服务器 IP 的情况。在高级参数中勾选该选项（`mode=provider`），仅支持 Mihomo、Stash 和 Surge 6 的完整配置，要求 HTTPS 订阅地址，Surge 6 限一条。目标或模式组合不支持时返回 400 `provider_unsupported`，地址不合法时返回 400 `invalid_url`。
- **422 或诊断为零输出**。检查 `filteredNodes`、`warnings`、`dnsStatus` 和目标客户端，再按[兼容性说明](configuration.md#节点兼容性)调整。不要为消除告警直接关闭证书校验。
- **429 `too_many_inflight` 或 503 `busy`**。前者表示单来源并发用尽，后者表示实例暂无可用槽位。按 `Retry-After` 等待。持续出现时核对受信代理和上游时延，再决定是否调整资源。

### 短链和托管

- **短链创建返回 `503 short_capacity`** 时，数据库里的有效短链已达 `SHORT_LINK_MAX_ACTIVE`。等待记录过期，或检查磁盘、备份容量后再调整上限。老短链仍可解析。离线迁移保留原记录，导入的有效短链也占用新建额度。
- **短链返回 `429 rate_limited`** 时，先按响应头 `Retry-After` 的秒数等待。创建短链同时受 10 分钟 10 次和默认 24 小时 50 次两种配额限制。只调高长期配额不会提高短期上限。IPv6 的同一 `/48` 还共享 10 分钟 20 次创建和 10 秒 120 次解析配额。若多人同时遇到限流，按[部署指南](deployment.md)核对反向代理来源，确认服务能区分客户端。
- **托管链接出现旧内容**。检查 `X-Subweb-Snapshot: stale`、最后成功时间与 `snapshotTooLarge`。轮换地址会使旧地址失效，客户端也要更新。
- **写入超时**。托管接口在通过校验后最多用 5 秒读取 JSON 请求体，读取完毕后使用转换时限。未读完上传就返回错误时，服务会关闭该 HTTP/1 连接。

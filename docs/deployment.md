# 部署与迁移指南

[全新安装](#1-全新单容器部署) · [反向代理](#反向代理与端口) · [systemd](#安装-systemd-单元) · [迁移短链](#迁移前检查) · [开发容器](#开发容器) · [构建与测试](#构建与测试) · [发布验收](#5-linux-systemd-验收边界)

| 手头有什么 | 使用方式 |
| --- | --- |
| 已发布的 Linux 安装包 | 第 1 节。包内有同版本的 CLI、模板和镜像摘要 |
| 源码 | 从[本地启动](../README.md#快速开始)或[开发容器](#开发容器)开始。源码不含发行包的镜像摘要文件 |
| 正在运行的 Redis + Linkvirel 短链站点 | 先读第 2 节。保留旧实例，另建目录、Compose 项目和端口 |
| 已运行的单容器站点 | 先做[备份与恢复演练](operations.md#备份与恢复)，再按[升级与回退](operations.md#升级与回退)操作 |

## 1. 全新单容器部署

### 安装前检查

- 使用 Linux amd64 或 arm64 主机，准备 Docker、支持 `up --wait` 的 Compose v2、Bash 和 `sha256sum`。核对 `docker context show`、`docker version` 和 `docker compose version`，确保指向本机。后续命令用同一部署账号和 Docker 上下文。
- 准备两个不同的域名分别提供工作台和转换 API。启用短链时再配置第三个域名。TLS 由宿主机反向代理终止，容器默认只发布到 `127.0.0.1:18080`。
- 确认安装目录、默认项目名 subweb 和宿主机端口未被其他实例占用。两份 Compose 模板默认限制为 1 GiB、1 CPU、256 PID 和 4 路转换并发。评估[内存与磁盘用量](operations.md#内存与磁盘用量)后再调整。

正式版标签（例如 `v1.0.1`）发布版本镜像并更新 `latest`。带预发布后缀（例如 `v1.0.1-rc1`）时只发布版本镜像，GitHub Release 标为预发布。部署时使用该版本的镜像摘要。本项目从 `v1.0.0` 开始独立发布。安装其他版本时，请同步替换下方示例中的版本号。

1. **校验并解压**。从可信的 GitHub Release 取得同版本的 `subweb-<版本>-linux-<架构>.tar.gz` 和 `SHA256SUMS.txt`。在下载目录执行以下 Bash 示例。先替换版本和架构。目标目录已存在时停止，避免覆盖原部署。

   ```bash
   (
     set -euo pipefail
     version=v1.0.1
     arch=amd64
     archive="subweb-${version}-linux-${arch}.tar.gz"
     awk -v file="$archive" '$2 == file { print; n++ } END { if (n != 1) exit 1 }' SHA256SUMS.txt |
       sha256sum -c -
     sudo mkdir -m 0755 /opt/subweb
     sudo tar --no-same-owner -xzf "$archive" -C /opt/subweb
   )
   ```

   压缩包顶层包含 `subweb`、`compose.yaml`、`.env.example`、`LICENSE` 和离线 `README.md`。四份手册为 `docs/architecture.md`、`docs/configuration.md`、`docs/deployment.md` 和 `docs/operations.md`。部署文件包括镜像摘要 `deploy/images.env`、Nginx 模板目录 `deploy/nginx` 和单元目录 `deploy/systemd`。随包脚本为 `scripts/verify-deployment.sh`、`scripts/verify-deployment-selftest.sh`、`scripts/verify-nginx-r50.sh` 和 `scripts/release-tags.sh`。将命令中的版本和架构替换为下载的文件名，架构为 `amd64` 或 `arm64`。

2. **生成配置**。进入新目录。若还没有可识别的 Compose 网桥，显式留空受信代理，仅启动回环服务。输入实际域名，按需开启短链或托管。确认后生成权限为 `0600` 的 `.env`。生成前不要把示例文件当作正式配置复制进去。

   ```bash
   cd /opt/subweb
   sudo ./subweb init --interactive --trusted-proxy-cidr ''
   ```

   已有同目录的可信网桥时，首次执行 `sudo ./subweb init --interactive` 可自动探测，或者传入已核实的单地址 CIDR。程序核对项目和容器工作目录，无法确定来源时要求显式指定。若已配置有效的固定摘要，重复初始化保留原代理设置，包括留空的设置。原镜像为标签、占位符或无效引用时请用 `--image` 指定有效摘要。

   首次纯转换安装可用下列非交互命令代替上面的交互命令。对已有实例使用这些开关会改变配置。

   ```bash
   sudo ./subweb init --app-domain sub.example.com --api-domain api.example.com \
     --short-links=false --managed=false --trusted-proxy-cidr ''
   ```

   如需先准备 Turnstile，非交互初始化时可同时传入 `--short-links=false --turnstile=true --turnstile-site-key <站点公钥> --turnstile-secret-stdin`。通过受保护的标准输入提供一行服务端密钥，避免写入命令历史。初始化会校验并保存两项值，缺少配对密钥时不会写入。以后运行 `./subweb init --short-links=true --short-domain <短链域名>` 即可复用。

3. **拉取并检查容器**。启动前的 `doctor` 会提示服务尚未运行。启动后的检查还会探测真实连接。

   ```bash
   sudo ./subweb doctor &&
     sudo ./subweb up &&
     sudo ./subweb doctor &&
     sudo ./subweb verify
   ```

   服务启动后，两个检查会经回环端口请求 `/readyz`，核对运行中的进程是否信任 TCP 对端。返回值只包含是否信任，不返回地址。探测到未受信的对端或旧版缺少诊断信息时，检查可能成功退出并打印 `TRUSTED_PROXY_CIDR` 警告。若宿主机反代使用此路径，先处理警告，否则多个客户端会共用限流与并发额度，Turnstile 也会收到代理地址。

   引导安装可用以下命令查看候选网关，项目名默认是 `subweb`。核实实际来源后，替换示例地址并重建服务。

   ```bash
   sudo docker network inspect --format '{{json .IPAM.Config}}' subweb_default
   sudo ./subweb init --trusted-proxy-cidr 192.0.2.1/32  # 替换为实测来源
   sudo ./subweb up --no-pull
   sudo ./subweb doctor
   sudo ./subweb verify
   ```

4. **验证部署模板**。在解压目录中先运行不启动容器的检查。路径和监听检查也适用于已调整安装目录或 HTTPS 端口的副本。

   ```bash
   bash scripts/verify-deployment.sh --check-unit-paths deploy/systemd
   bash scripts/verify-deployment.sh --check-listener < deploy/nginx/subweb.conf
   ```

   在具备 Docker、Compose、OpenSSL、curl 和 Linux `systemd-analyze` 的隔离环境中运行 `bash scripts/verify-deployment.sh`。脚本使用临时证书、回环端口和固定摘要的 Nginx 镜像，首次运行可能下载镜像。主机隔离检查中，上游关闭时已知主机返回 502、未知主机关闭连接才符合预期。随后在独立容器内启动纯 Nginx 本地模拟上游，验证响应头、请求缓冲和慢客户端释放。整个部署验收无需 Go 工具链或源码模块文件。线上已知域名返回 502 仍属故障。

   脚本还会针对发行模板的默认请求体上限，向临时环境的 `/managed-api/links` 提交合成 JSON。112 KiB 和 128 KiB 应被转发，128 KiB 加 1 字节必须由 Nginx 返回 413，且新日志必须显示 `upstream_status=-`。对于调高上限的站点，请保留发行模板用于默认门禁，另行按实际限额检查站点副本。

   对未知主机，curl 可能报告空响应（52）或 TLS 读取失败（56）。两种情况都须满足 HTTP 状态为 `000`，且测试容器的 `subweb-http-failures.log` 恰好新增一条 HTTPS 444 记录，未访问上游。请保留用于验证的模板日志路径、字段顺序和 444 记录。

   脚本在临时目录中校验项目的三个服务和两个定时器，使用临时可执行文件、Docker 服务和基础目标的占位单元，避免加载宿主机的无关服务。校验器输出任何告警都会失败。实际宿主机的依赖与定时任务仍需按[真机验收要求](#5-linux-systemd-验收边界)验证。

   执行 `bash scripts/verify-deployment-selftest.sh` 可验证 8443 监听，并确认损坏的 Compose、Nginx 和 systemd 副本都会被拒绝。以整个自检的退出码和末尾提示为准。只需检查脚本结构与监听解析时，运行 `bash scripts/verify-deployment-selftest.sh --static`，无需启动 Docker。

   上线前按下方说明设置[反向代理与端口](#反向代理与端口)，校验实际证书与每个入口。模板检查不能代替真实请求。

5. **按需安装系统服务**。使用 [systemd 单元](../deploy/systemd/)前先确认正常拉取、启动和健康检查均已通过。纯转换站点同时关闭短链与托管时不创建数据库，不需要备份和校验定时器。

### 反向代理与端口

使用 [Nginx 模板](../deploy/nginx/subweb.conf)时，将配置放在 `http` 上下文中。模板要求 Nginx 1.25.1 或更新版本并启用 HTTP/2 模块。核对以下位置后执行 `sudo nginx -t`，通过后才重载。

| 配置位置 | 要检查的内容 |
| --- | --- |
| 两组 `server_name` 和 `$subweb_https_origin` | 同步替换域名以及完整 HTTPS 地址。关闭短链时移除短链域名映射和监听主机名 |
| `$subweb_route` | 两条短链路由正则中的域名都要改，点号要转义，例如 `go\.yourdomain\.com`。未启用短链时移除这两条规则 |
| `ssl_certificate` 与 `ssl_certificate_key` | 改成实际路径，证书需覆盖全部启用域名。先核实模板中 HSTS 的 `includeSubDomains` 适用范围 |
| 上游、Host 与来源 | 指向 `127.0.0.1:${SUBWEB_PORT}` 对应的实际数字端口。保留 `Host`，清空外来 `X-Subweb-Proxy-Check`，核实可信对端 |
| 请求行与超时 | 查询串默认上限 16 KiB。若调大，单个请求行缓冲区要能容纳完整请求行。读超时需覆盖转换总时限 |
| 请求体缓冲 | `client_max_body_size` 默认 `128k`，覆盖短链 16 KiB 和托管 JSON 默认 112 KiB。若调大 `CONVERSION_MAX_REQUEST_BYTES`，同步调整请求行缓冲和请求体上限，后者应至少为 `16 KiB + 6 × 查询串上限`。Nginx 可以在应用鉴权前缓冲请求体，避免预留过大的上限 |
| 自定义 HTTPS 端口 | 同步修改 IPv4 和 IPv6 的 `listen`、HTTPS 跳转地址、防火墙，以及相应的 `APP_ORIGIN`、`API_URL`、`SHORT_ORIGIN` |

默认使用 443。变更到 8443 时可参考[公开地址配置](configuration.md#站点地址和代理)。站点各自使用不同端口时，应为实际入口分别配置对应监听和证书，不能只改环境变量。

模板把 IPv4 和 IPv6 的 80 端口设为 `default_server`，请处理与已有默认站点的冲突。模板中的 HTTP 和 HTTPS 块都会拒绝未匹配的 Host。若同一台主机还有其他 HTTPS 站点，也要单独验证未知域名最终命中的虚拟主机。

`TRUSTED_PROXY_CIDR` 必须匹配容器看到的反代来源。宿主机通过 Docker bridge 转发时通常是网桥网关。容器内反代或其他路径须单独核实，回环检查只覆盖本机发布端口。网络重建、Docker 网络模式或代理位置改变后须重新确认。只信任实际使用的单个地址，IPv4 写 `/32`，IPv6 写 `/128`。升级前核对旧配置，宽网段将被拒绝。能从受信任来源连接的进程可以伪造转发头，包括同一宿主机上能访问该回环端口的进程。

确认所有启用域名的 HTTP 请求均 301 跳转到对应 HTTPS 地址，非标准端口没有丢失。用无凭据的探针分别验证证书和主机路由。例如将下列域名改为真实值，非标准端口写在域名后面。

```bash
curl -fsS https://sub.example.com/readyz
curl -fsS https://api.example.com/healthz
```

工作台应能加载 `/conf/config.js`，浏览器诊断应能使用 API。请用不同网络的客户端核实限流额度独立。不要将真实订阅作为健康检查地址。

### 安装 systemd 单元

默认安装目录是 `/opt/subweb`。主服务通过 `up --no-pull` 管理 Compose，停止单元会执行 `down`。它使用 `Type=oneshot` 与 `RemainAfterExit=yes`，`active (exited)` 不能证明应用健康。

以下命令仅用于全新安装。若系统已有同名文件或覆盖配置，先比对并备份，再按维护计划更新。已有镜像且主服务就绪后再启用开机启动。

```bash
cd /opt/subweb
sudo install -m 0644 deploy/systemd/subweb.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now subweb.service
sudo ./subweb verify
```

仅在已启用持久化且手动备份、校验都成功后安装两个定时器。

```bash
sudo install -m 0644 deploy/systemd/subweb-backup*.service \
  deploy/systemd/subweb-backup*.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now subweb-backup.timer subweb-backup-verify.timer
systemctl list-timers --all 'subweb-backup*'
```

三个服务均禁止提权，使用私有临时目录并限制内核参数和控制组写入。备份和校验单元还启用 `ProtectSystem=strict`，允许写入 `/opt/subweb`。调整安装目录时请同步更新 `ReadWritePaths`。它们仍需访问 Docker 套接字，不能将这些限制视为 Docker 权限隔离。

启用短链或托管订阅后可安装两个定时器。`subweb-backup.timer` 每天 03:15 触发备份，`subweb-backup-verify.timer` 每月首个周日 04:15 触发校验，均按主机本地时间并附加最多 15 分钟的随机延迟。月度校验服务通过 `Requires` 和 `After` 依赖每日备份使用的 `subweb-backup.service`，会先执行备份，再校验最新快照。

## 2. 从 Redis 和 Linkvirel 迁移短链

### 迁移前检查

只迁移旧版短链数据。保持原服务可回退，先在独立目录演练。以下操作使用有权限读取配置并运行 Docker 的同一账号，示例路径均需按实际环境替换。

1. **初始化新站点前**，备份旧 Redis 和原有配置。直连 Redis 时需要把原站点的 `SHORTLINK_REDIS_PASSWORD` 实际密码单独保存到仅迁移用户可读写的 `0600` 文件（示例为 `/path/to/redis-password`），文件只放密码。请直接指定普通文件。组或其他用户有任意权限时会拒绝读取，符号链接、目录和命名管道也会被拒绝。新站点的 `init` 会移除旧键，迁移命令读取 `--redis-password-file` 指定的文件，省略时读取环境变量 `REDIS_PASSWORD`。
2. 将 Subweb 发行包解压到独立的新目录（例如 `/opt/subweb-new`）。**在第一次初始化前**选择一个未被占用的项目名和回环端口。以下示例假设项目名 `subweb-new`、端口 `18081` 均空闲。新旧部署的默认项目名都是 `subweb`，同名时 `up` 或 `down` 可能通过 `--remove-orphans` 移除旧 Redis 和 Linkvirel 容器。不要复用旧目录、项目名或卷。

   在新安装目录中按第 1 节的引导方式初始化。下列命令仅在 `.env` 不存在时创建文件。如果已有配置，先核对并编辑项目名和端口，保留其他配置。新网桥建立前显式留空受信代理，不要开放外部入口。

   ```bash
   cd /opt/subweb-new
   (umask 077 && set -C && printf '%s\n' 'COMPOSE_PROJECT_NAME=subweb-new' > .env) &&
     ./subweb init --interactive --port 18081 --trusted-proxy-cidr ''
   ```

   在交互提示中启用短链并核对短链域名。确认 `.env` 内的 `COMPOSE_PROJECT_NAME`、`SUBWEB_PORT` 和镜像摘要正确，再继续。旧项目的网关不能直接用于新项目。

   非交互初始化时，如果 `.env` 只预置了 `COMPOSE_PROJECT_NAME` 等辅助设置，短链默认关闭。迁移短链时需明确传入 `--short-links=true` 和 `--short-domain`，并配置人机验证。重新初始化已有应用时，显式保存的短链开关会继续生效。

   systemd 服务模板默认使用 `/opt/subweb`。若新站点保留在 `/opt/subweb-new`，在安装模板前，将主服务和备份、校验服务的 `WorkingDirectory`、`ExecStart`、主服务的 `ExecStop` 和两个备份单元的 `ReadWritePaths` 同步改为新安装路径。确认服务使用新目录内的 `.env`，切换流量时将 Nginx 上游端口与该文件的 `SUBWEB_PORT` 对齐。

3. 在新目录执行 `docker compose --env-file .env -f compose.yaml pull subweb` 准备镜像。冻结 Linkvirel 对旧 Redis 的写入后，选择直连 Redis 或导出 TSV。容器模式下，`nonroot` 容器在新项目的 `subweb-data` 卷中事务导入短链。已有记录会保留，短码相同但目标或到期时间不同会令整批导入回滚。

### 选择一种导入方式

**同机 Redis**。从宿主机连接已授权的回环地址。辅助键 `myurl:`、过期键和无效短码会跳过。保留短码会中止导入，指定 `--strict` 后还会拒绝其他不符合格式的键。

```bash
cd /opt/subweb-new
./subweb migrate-redis --target container --redis-addr 127.0.0.1:6379 \
  --redis-password-file /path/to/redis-password
```

**跨主机 Redis**。使用 TLS，证书须受系统信任并匹配主机名。

```bash
./subweb migrate-redis --target container --redis-addr rediss://redis.example.com:6379 \
  --redis-password-file /path/to/redis-password
```

**离线 TSV**。每行使用制表符分隔短码、目标 URL 和绝对过期时间。导出文件含敏感地址，限制权限并放在仓库外。

```bash
./subweb migrate-redis --target container --tsv /path/to/links.tsv \
  --tsv-expiry-unit=milliseconds
```

本地与容器模式均接受最多 100000 条记录，TSV 原始文件最多 32 MiB。支持 LF 和 CRLF 换行，文件开头可带一个 UTF-8 BOM。重复或出现在其他位置的 BOM 会导致整批拒绝。Redis 直连导入最多保留 100000 个不同的候选短码，跳过的辅助键和无效键不占候选额度，严格模式仍会拒绝无效键。扫描最多 100000 页，累计最多处理 400000 个返回项，包含重复项和跳过项，单次 RESP 数组最多 100000 项。短码与 URL 字节合计上限为 32 MiB。容器模式另有 32 MiB 的 JSON 传输上限，包含字段和转义开销，超限错误会报告编码后及短码与 URL 的字节数。

秒级时间戳使用 `--tsv-expiry-unit=seconds`。默认 `auto` 保留常见秒级和毫秒级时间戳的推断规则，拒绝可被解释为异常远期的 11 位值。历史导出应始终显式指定单位。到期列为空、`0` 或 `-1` 表示永久链接。

Redis 7 及以上通过 `PEXPIRETIME` 读取绝对过期时间。若 `COMMAND INFO` 不可用，会先尝试 `PEXPIRETIME`，仅在服务器报告未知命令时回退到旧版本流程。旧版本需允许迁移账号执行 `EVAL`，以及脚本内的 `TIME` 和 `PTTL`，以 Redis 服务端时钟计算绝对过期时间。若账号无法执行这些命令，可改用含绝对过期时间的 TSV 导入。

### 迁移后核对与回退

导入完成后，`migrated N/M short links` 的 `N` 包含目标和到期时间相同的已有记录，跳过已过期记录。原先运行的新站点服务会在导入前停止，导入后尝试重启。原先停止或尚未启动的服务会保持停止，导入成功后先执行 `./subweb up --no-pull`。两种情况都要在新站点启动后检查新项目的网桥。仅当核实宿主机反代来源与网关一致时，才回填该单个地址。替换下例的项目名与示例地址，IPv6 地址使用 `/128`。

```bash
docker network inspect --format '{{json .IPAM.Config}}' subweb-new_default
./subweb init --trusted-proxy-cidr 192.0.2.1/32  # 替换为新站点核实过的来源地址
./subweb up --no-pull
./subweb doctor
./subweb verify
```

确认受信代理检查无告警并复核多个客户端的独立额度，再检查旧短链的跳转目标与到期时间。保留旧项目及备份直至核验完成，再切换流量。

如导入失败，先查清是否为超限、短码冲突、绝对时间单位或服务重启失败。未切流量前可继续使用原系统。切换后如有新增记录，回退前先冻结写入并核对两侧差异，避免丢失新建链接。

## 开发容器

在源码目录中使用独立项目和专用环境文件。示例占用回环端口 18081，先确认端口与项目名未被占用。不要复用生产 `.env`。以下命令在文件已存在时停止创建，请核对现有值再运行。

```bash
(
  umask 077
  set -C
  cat > .env.dev <<'DEV'
APP_DOMAIN=studio.example.test
API_DOMAIN=api.example.test
API_URL=https://api.example.test
SUBWEB_PORT=18081
SHORT_LINKS_ENABLED=false
MANAGED_SUBSCRIPTIONS_ENABLED=false
DEV
)
```

确认当前 shell 没有覆盖上述设置的同名环境变量。先校验，再构建和启动。

```bash
docker compose --env-file .env.dev -p subweb-dev -f compose.dev.yaml config --quiet &&
  docker compose --env-file .env.dev -p subweb-dev -f compose.dev.yaml up --build -d --wait
curl -fsS --noproxy '*' -H 'Host: studio.example.test' http://127.0.0.1:18081/readyz
```

直接用 IP 作 Host 会收到 421。需要浏览器联调时优先使用[本地 Vite 代理](../README.md#从源码启动工作台)，或为两个域名配置本地解析和受信任的 HTTPS 反代。测试完成执行 `docker compose --env-file .env.dev -p subweb-dev -f compose.dev.yaml down`，保留命名卷。

## 构建与测试

以下步骤需要完整源码。使用 Go 1.27.5、Node.js 24、npm 11。前端构建只打包允许的文件。仓库中的 `frontend.0.zip` 是保证 Go 嵌入模式有效的空文件。只有成功构建的 `frontend.1.zip` 才包含页面，前端变更后需要重新编译 Go 程序。

```bash
npm ci
npm run typecheck
npm test
npm run build
test -s internal/webui/dist/frontend.1.zip
go vet ./...
go vet ./scripts/testdata/redis-verify.go
go test -race -count=1 ./...
CGO_ENABLED=0 go build -trimpath -o subweb ./cmd/subweb
```

在能使用 Docker、Bash、curl 和 jq 的环境中构建同一份候选源码的本地镜像。后续示例均使用 `subweb:ci`。若该标签已占用，请换用独立标签并同步替换。

```bash
docker build --build-arg VERSION=ci -t subweb:ci .
bash scripts/smoke-container.sh subweb:ci
```

冒烟脚本只用已有镜像和合成节点，在随机回环端口检查页面、健康、转换和诊断。第二个临时容器使用内存文件系统，检查非 root 运行、短链 302 与托管创建。脚本不挂载现有数据卷。

### 源码资源回归

以下脚本随完整源码提供。使用与候选构建一致的 Go 工具链和本机 Docker，引擎须支持 cgroup v2。先准备脚本中固定摘要的 Nginx 镜像，再从源码根目录依次执行。

```bash
bash scripts/testdata/test-resource-timing.sh
umask 077
bash scripts/verify-resource-r56.sh
bash scripts/verify-resource-r55.sh
bash scripts/verify-resource-r54.sh
bash scripts/verify-resource-r53.sh
bash scripts/verify-resource-r52.sh
bash scripts/verify-resource-r51.sh
bash scripts/verify-resource-r50.sh
```

每组使用隔离的 1 GiB、1 CPU、256 PID cgroup，核对峰值与 OOM/OOMKill。常规夹具以 UID 65532、只读文件系统和离线网络执行，R53 另有受限 root 属主夹具。各脚本保留自己的专项峰值门限。R50、R51、R52 均独立校验 R50 的 200 ms 耗时中位数，R52 另校验名称碰撞、fake-ip 正则和 YAML merge。计时选择器使用三个新测试进程，Go 测试同时检查确定性预算与结果。

R56 保留 R55 和 R54 回归，R52 汇总 R47–R51 历史夹具。按实际执行组数记录结果，共用的历史夹具仍可能在多个脚本中重复运行。rootless/userns 与独立 Linux systemd 的运行时行为需在对应环境复验。

## 3. 从源码复验长稳

在源码根目录使用本机 Docker 的 Unix 套接字和已构建的本地镜像。以下两个脚本只随源码提供。引擎测试需要已缓存的 Go 模块，HTTP 测试使用 Python 3 标准库。先离线自检，再分别运行至少 300 秒的负载。

```bash
bash scripts/soak-engine.sh . subweb:ci --compile-only
python3 -I scripts/http-gate.py --self-test
bash scripts/soak-engine.sh . subweb:ci
python3 -I scripts/http-gate.py subweb:ci
```

每个临时容器限 1 CPU、1 GiB 和 256 PID。引擎测试断网。4 个工作协程各先执行一次 59,999 条域名规则加 MATCH 的转换，随后在 300 秒测试窗口的剩余时间内循环执行小规则转换。`conversions` 是两种负载合计的转换总数，`60000-rule-conversions` 是其中的大规则转换次数，预期为 4。HTTP 测试只发布到本机回环随机端口，关闭短链和托管，用合成内联 URI 检查转换、诊断、CORS 和就绪状态。4 个线程每半秒各发送一个请求，每轮有一次诊断。脚本要求至少 1,000 次成功转换且有诊断结果，出现错误、重启、异常退出或 OOM 即失败，退出时清理自己创建的容器。两种计数对应不同负载。

已归档的长稳记录按轮次分别校验。除复算采样最大值、计数和请求节拍外，测试还会核对全文的 SHA-256，以覆盖每次采样中的内存、CPU、PID 和镜像标识。新测量应另存一份记录，保留历史文件的原始字节。

## 4. 从源码复验浏览器与 Redis 迁移

**发布前检查清单**

- `go test -count=1 -run Release ./internal/ctl` 在本地检查发布工作流的标签触发条件、权限、唯一任务、步骤顺序、动作提交和输入参数。升级动作或调整步骤时须同步复核测试中的允许列表。仓库名和标签步骤可以用反斜杠续行，闭合引号与 `>>` 之间可省略空格。引号外的重定向、管道和连接符可以紧邻参数，但更换操作符、把 `>>` 拆成 `> >`、追加其他命令或在注释末尾和命令结尾留下悬空续行都会被拒绝。
- CI 和 Release 工作流显式执行浏览器、Redis 离线自检、Redis 就绪与诊断的模拟测试，并单独检查 `scripts/testdata/redis-verify.go`。这些步骤不启动浏览器或拉取 Redis 镜像。
- 打标签前，发布负责人须在可运行带沙箱 Chrome 和本机 Docker 的隔离环境中，使用同一候选提交构建前端和镜像，执行本节两条完整门禁。托管工作流只跑离线部分，完整检查依赖本机浏览器、临时证书和 Docker 运行条件。
- 记录候选提交、Chrome 版本、Subweb 与 Redis 镜像摘要、完整命令、退出码及脱敏结果。两项均须通过并复核证据。失败、跳过、缺少证据或候选代码已变更时不得发布。变更后重新验收。独立 Linux 主机的验证要求见第 5 节。

### 浏览器

以下测试只随源码提供。使用已缓存的 Go 模块、已构建的前端、支持 `-addext` 的 OpenSSL 和可写的临时目录。浏览器脚本需要 Node.js 24 和本地 Chrome 或 Chromium。macOS 默认使用标准安装路径，Linux 默认使用 `/usr/bin/chromium`，可用 `CHROME_PATH` 指定本机可执行文件。请使用普通用户并保留 Chrome 沙箱。

```bash
node scripts/browser-gate.mjs --self-test
node scripts/browser-gate.mjs
```

自检只检验输入约束。正式检查使用独立配置目录、临时证书和调试管道，在本机回环随机 HTTPS 端口加载实际页面。验证 CSP 拦截、非 443 地址、Host 尾点、跨域诊断、短链创建与 302 跳转。仅发送合成节点，检查跳转响应后停止。退出时删除临时配置、测试库和证书，不安装根证书。

### Redis 迁移

Redis 验收需要 Python 3、本机 Docker Unix 套接字和已构建的本地 Subweb 镜像。下例使用 `subweb:ci`，请替换为本次构建的可信镜像。脚本不拉取镜像。首次准备 Redis 时按下列摘要下载，已有该镜像可跳过下载。

```bash
python3 -I scripts/redis-gate.py --self-test
python3 -I -O scripts/testdata/test_redis_gate.py
docker pull redis:7-bookworm@sha256:6b645a37f49b0546582468706b32e71a8b7fbb5ba4583d0f9e27a8004716b738
python3 -I scripts/redis-gate.py subweb:ci
```

正式检查在断网 Redis 容器内生成 6,144 条合成短链、过期键与无关键。迁移进程共享其回环网络，不发布端口。验证错误证书与密码、严格模式、SCAN 途中 SIGTERM、重试和冲突处理。只读校验器 `scripts/testdata/redis-verify.go` 逐条比对原有记录、导入的 URL、毫秒级绝对到期时间和索引。失败或正常结束时清理测试容器及临时目录。启动时最多探测 50 次，间隔 0.1 秒，单次上限 5 秒，总期限 20 秒。Redis 尚未开始监听或未返回 `PONG` 时重试，耗尽次数或期限报告 `Redis 7 not ready`。Docker 命令超时、权限不足、容器停止或不存在、守护进程连接失败时立即报告脱敏错误类别。构建失败只显示校验器行列和可识别的错误类别，详细编译错误可在源码目录运行 `go vet ./scripts/testdata/redis-verify.go` 查看。请勿归档测试库、凭据或容器日志。

## 5. Linux systemd 验收边界

`systemd-analyze verify` 只能验证单元配置。发布评审还需在授权的独立 Linux 主机上，使用待验收版本、隔离测试目录和合成短链，记录主机与 systemd 版本、单元生效配置、timer 实际触发时间和服务退出状态。核对 `ProtectSystem=strict` 下备份与校验单元能写入 `/opt/subweb/backups`，在隔离实例恢复该备份并验证原短链返回 302、目标和过期时间一致。证据只保留脱敏结果。未完成以上步骤时，真机项保留为未验证。

建议按下列顺序复核，不以静态校验代替定时触发。

| 步骤 | 需要记录的结果 |
| --- | --- |
| 确认环境 | 主机和 systemd 版本、候选标识、镜像摘要、临时项目与端口隔离情况 |
| 核实单元 | 检查实际加载的 `WorkingDirectory`、`ReadWritePaths` 和 `ProtectSystem`，确认两项备份服务使用独立测试目录 |
| 等待定时触发 | 记录两项 timer 的实际触发、备份先于校验的顺序、服务退出状态、快照与校验和的生成 |
| 在隔离实例恢复 | 校验后按[恢复演练](operations.md#恢复前先演练)操作，比较短链的 302 目标和绝对到期时间，记录脱敏结果 |

只有当前候选版本的检查通过、阻断及高优先级问题复核完成后，才进入发布决策。独立主机验证缺失时保留未验证状态，任何豁免须单独书面记录。不得将镜像构建成功或历史记录当作当前生产验收结论。

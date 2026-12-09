# Docker 部署

Subweb 生产部署采用**预构建发布包 + 单一静态二进制 `subwebctl` + 分层 Compose**：

- 基础层 [`compose.yaml`](../compose.yaml)：运行 `gateway`（Go 单二进制）和 `subconverter`（由 [`Dockerfile.subconverter`](../Dockerfile.subconverter) 固化内置策略、以非 root `101:101` 全只读运行，无宿主机 bind mount）。
- 短链层 [`compose.shortlinks.yaml`](../compose.shortlinks.yaml)：新增 `linkvirel` 与 `redis`（`redis-data` 卷）。
- 托管订阅层 [`compose.managed.yaml`](../compose.managed.yaml)：按需启用可轮换、可撤销的管理员托管订阅链接。

**宿主机前置条件仅需 Docker Engine 27+ 与 Docker Compose v2**，无需安装 Node.js、`gh` CLI 或克隆源码仓库。公网部署必须在外层 HTTPS 代理启用认证（如 Cloudflare Access、VPN 或 Basic Auth），切勿直接把容器端口暴露到公网。

## 1. 下载发布包并初始化（交互式向导）

从 GitHub Releases 下载对应架构的部署包（`linux/amd64` 或 `linux/arm64`），核对 `SHA256SUMS` 后解压：

```sh
mkdir -p /opt/subweb
tar -xzf subweb-vX.Y.Z-linux-amd64.tar.gz -C /opt/subweb
cd /opt/subweb
./subwebctl init
./subwebctl up
```

不带参数的 `./subwebctl init` 启动交互式安装向导：

1. 依次询问 APP 域名、API 域名、是否启用短链（仅启用短链时询问 SHORT 域名和 Turnstile Site Key）、是否启用托管订阅以及可选 `TRUSTED_PROXY_CIDR`。
2. 优先读取发布包内置的不可变 `deploy/images.env` 与 [版本锁](../deploy/versions.lock.json)（锁定外部依赖镜像 digest；也可通过 `--version vX.Y.Z` 经 GHCR 原生 OCI API 解析不可变 manifest digest，或直接传入 `--image`）。
3. 展示不含 Turnstile Secret Key 的确认摘要；只接受 `yes` 才会继续。
4. 仅启用短链时，确认后才通过隐藏终端输入读取 Turnstile Secret Key；随后原子写入权限为 `0600` 的 `.env`（包含自动计算的 `COMPOSE_FILE`）以及短链所需的 `linkvirel.env`。

启用短链时，Turnstile Site Key 与 Secret Key 必须由部署者提供。内部 64 位十六进制密钥（`IP_HASH_SECRET`、`LINKVIREL_API_TOKEN`、`SHORTLINK_REDIS_PASSWORD`、`MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN`）由 `subwebctl init` 自动生成并在重复初始化时保持稳定（除非显式传入 `--rotate-secrets`）。不会使用 `latest`，版本 tag 也不会直接写入运行时配置。

## 2. 自动化（非交互）初始化

适合 CI、Ansible 或脚本化部署；Turnstile Secret Key 必须通过 `--turnstile-secret-key-stdin` 从标准输入管道传入，严禁作为命令行参数：

```sh
./subwebctl init \
  --app-domain app.example.com \
  --api-domain api.example.com \
  --short-links-enabled true \
  --short-domain short.example.com \
  --turnstile-site-key '<site-key>' \
  --turnstile-secret-key-stdin <<'EOF'
<secret-key>
EOF

./subwebctl up
```

也支持直接指定不可变镜像输入（`--version` 与 `--image` 互斥，不要将 `latest` 或发布版本 tag 传给 `--image`）：

- `--version vX.Y.Z` 仅通过 GHCR 解析不可变 manifest digest（无需 `gh` CLI）。
- `--image` 是直接传入的、与 registry 无关的不可变 digest 镜像输入（例如 `--image ghcr.io/keleyaa/subweb@sha256:<digest>` 与 `--subconverter-image ghcr.io/keleyaa/subweb-subconverter@sha256:<digest>`）；Docker Hub 与 GHCR 的 release digest 是等价的直接来源。

## 3. 日常管理与自检

```sh
./subwebctl doctor         # 预检 Docker、.env 0600 权限、linkvirel.env 一致性与 Compose 配置
./subwebctl status         # 查看服务运行状态
./subwebctl logs gateway   # 查看 Gateway 日志
./subwebctl verify         # 校验配置并探测回环 /healthz
./subwebctl down           # 停止并移除容器（绝不带 --volumes，保留数据卷）
```

生产命令要求 `.env` 是权限 `0600` 的普通文件（非符号链接），并内置文件锁防止并发写冲突。`./subwebctl down` 停止服务并移除容器，不使用 `--volumes`。因为 `.env` 已写入准确的 `COMPOSE_FILE`，直接运行原生 `docker compose ps` 也会自动命中相同分层文件。切勿执行 `cat .env` 或把密钥粘入日志/截图。

## 4. 外层 TLS 反向代理

短链启用时外层反向代理转发 `APP_DOMAIN`、`API_DOMAIN` 和 `SHORT_DOMAIN` 到 `http://127.0.0.1:<SUBWEB_PORT>`：

- `APP_DOMAIN`：前端与 APP 短链/托管管理接口
- `API_DOMAIN`：转换 API 与托管订阅拉取
- `SHORT_DOMAIN`：短码跳转

短链关闭时不设置 `SHORT_DOMAIN` 或短链路由，外层反向代理只转发 `APP_DOMAIN` 和 `API_DOMAIN` 到 `http://127.0.0.1:<SUBWEB_PORT>`。外层代理负责 TLS 证书、HSTS、访问认证和公网 DNS，必须保留原始 `Host` 并按代理实际地址配置 `TRUSTED_PROXY_CIDR`。参考模板见 [外部 TLS 反向代理示例](deployment-nginx.md)。

## 5. 仅转换模式（关闭短链）

在向导中选择 `false`，或命令行传入 `--disable-short-links`：

```sh
./subwebctl init \
  --app-domain app.example.com \
  --api-domain api.example.com \
  --disable-short-links
./subwebctl up
```

关闭短链时不会询问 SHORT 域名、Turnstile Site Key 或 Secret Key，也不会启用短链存储；`COMPOSE_FILE` 自动设为 `compose.yaml`，只运行 `gateway` 和 `subconverter` 两个服务。

## 6. 升级、备份与恢复

启用短链时先备份 Redis RDB 快照，再执行原子升级：

```sh
./subwebctl backup --output /var/lib/subweb-backups/links-$(date -u +%Y%m%dT%H%M%SZ).rdb
./subwebctl upgrade --version vX.Y.Z
./subwebctl status
```

- 升级也可传入新版发布包的 `--images-env /path/to/deploy/images.env`，或显式传入 `--image` + `--subconverter-image`。
- `subwebctl upgrade` 先校验新旧 Compose 配置、拉取不可变镜像并 `--wait` 等待健康，全部通过后才原子替换 `.env`；若启动失败，自动切回原 `.env` 并恢复旧栈，绝不删除任何数据卷。
- 由于 `subconverter` 已固化在不可变镜像中，升级即原子切换内置规则与模板，不再存在旧 `/base` 命名卷漂移问题。
- `./subwebctl restore --backup /absolute/path/backup.rdb --confirm-stop-writes` 仅在短链启用时可用，恢复前会校验 SHA-256 与 `redis-check-rdb` 完整性。详见 [运维](operations.md#数据与备份)。

## 7. 可选：托管订阅链接

托管订阅使用独立的 `/managed/` 路径和 `managed-subscriptions` SQLite 命名卷，供自托管管理员发行可轮换、可撤销的订阅链接，默认关闭。现在由 `subwebctl` 一等支持：

```sh
./subwebctl init \
  --app-domain app.example.com \
  --api-domain api.example.com \
  --disable-short-links \
  --managed-subscriptions
./subwebctl up
```

启用后 `subwebctl` 会自动把 `compose.managed.yaml` 追加到 `COMPOSE_FILE`，并在 `0600` 的 `.env` 中生成独立的 64 位小写十六进制 `MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN`。

- 管理员在网页提交发布令牌；每条链接另有一次性显示的管理令牌，用于查询、轮换或撤销。
- 每条链接默认 90 天有效、每实例最多 128 条；`managed-subscriptions` 卷含转换参数，请独立做好受限备份。
- 默认不缓存转换结果快照；仅当部署者启用 `--managed-snapshots` 且创建者主动勾选时，才保存不超过 256 KiB 的最近有效结果用于上游故障回退。

## 8. 从源码构建 `subwebctl`

如需从源码仓库自行构建或参与开发：

```sh
git clone https://github.com/keleyaa/subweb.git
cd subweb
npm run build:subwebctl
./subwebctl --help
```

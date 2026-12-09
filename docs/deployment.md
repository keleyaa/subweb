# 部署索引

Subweb 生产部署采用**零宿主机工具链的分层 Docker Compose** + 单一静态 Go 控制工具 `subwebctl`：宿主机只需 **Docker Engine + Docker Compose v2**，无需安装 Node.js、`gh` CLI 或克隆整套源码仓库。

- **仅转换（两服务）**：[`compose.yaml`](../compose.yaml) 运行 Go Gateway 与自包含 SubConverter（无宿主机配置挂载、非 root 全只读）。
- **启用短链（四服务）**：在 `compose.yaml` 之上叠加 [`compose.shortlinks.yaml`](../compose.shortlinks.yaml)，新增 Linkvirel 与 Redis。
- **可选托管订阅**：在以上任一模式上叠加 [`compose.managed.yaml`](../compose.managed.yaml)，由 `subwebctl init --managed-subscriptions` 自动写入 `COMPOSE_FILE`。

项目仅公开一个由 Gateway 绑定到宿主机 loopback 的 HTTP 端口。公网 DNS、TLS 证书、80/443 端口和外层反向代理由部署者负责；外层代理必须保留原始 Host。短链启用时外层反向代理转发 `APP_DOMAIN`、`API_DOMAIN` 和 `SHORT_DOMAIN` 到同一个 Gateway 端口。短链关闭时不设置 `SHORT_DOMAIN` 或短链路由，外层反向代理只转发 `APP_DOMAIN` 和 `API_DOMAIN`。

| 方式 | 适用场景 | 入口 | 合同 |
| --- | --- | --- | --- |
| [Docker 部署](deployment-docker.md) | 推荐生产部署（发布包 + `subwebctl`） | 外层 TLS 代理转发到 `127.0.0.1:<SUBWEB_PORT>` | 零 Node/gh/git 依赖 |
| [单台 Linux VPS](deployment-vps.md) | systemd 托管、定时备份与外部 Nginx | `/opt/subweb` 与外部 TLS | 标准 systemd 模板调用 `subwebctl` |
| [本机源码](deployment-local.md) | 开发、调试和本地集成 | Vite 与 Gateway 两个 loopback 端口 | Compose 加 Vite |

## 生产模式与镜像合同

短链启用时需要 `APP_DOMAIN`、`API_DOMAIN`、`SHORT_DOMAIN` 三个不同域名，以及 Cloudflare Turnstile、IP 哈希密钥和 `redis-data` 卷。短链创建地址固定为 `https://${SHORT_DOMAIN}/<code>`，Turnstile hostname 校验使用 `${APP_DOMAIN}`。短链关闭时不需要 `SHORT_DOMAIN` 或 Turnstile 私钥；API 和 APP 仍由 Gateway 提供，SubConverter 仍通过内部 egress 边界运行。

Linkvirel、Redis 以及 SubConverter 基础镜像的外部版本与不可变 digest 由 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 锁定；Gateway 发布镜像与自包含 `subweb-subconverter` 镜像由 release workflow 独立构建，推送 `vX.Y.Z` Git tag 自动发布，并同步生成含固化 `deploy/images.env` 与静态 `subwebctl` 的部署包。

部署时，`--version vX.Y.Z` 仅通过 GHCR 原生 OCI API 解析为不可变 manifest digest；直接 `--image` 只接受与 registry 无关的 `repository@sha256:<digest>` 引用，不能传入 Git tag 或 `latest`，运行时也不会保存版本 tag。

生产前建议阅读 [配置](configuration.md)、[架构](architecture.md)、[安全边界](security.md) 和 [运维](operations.md)。

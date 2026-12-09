# 容器部署合同

以分层 Compose 文件 [`compose.yaml`](../compose.yaml)、[`compose.shortlinks.yaml`](../compose.shortlinks.yaml) 和 [`compose.managed.yaml`](../compose.managed.yaml) 为准。历史 SQLite 部署只用于 [v1.2.0 迁移与回滚](rollback-v1.md)，不是当前生产模式。

| 模式 | Compose 组合 | 服务 | 必需域名 | 持久化卷 |
| --- | --- | --- | --- | --- |
| 仅转换（基础层） | `compose.yaml` | Gateway、SubConverter | APP、API | 无 |
| 短链启用 | `compose.yaml` + `compose.shortlinks.yaml` | Gateway、SubConverter、Linkvirel、Redis | APP、API、SHORT | `redis-data` |
| 托管订阅（可叠加） | 以上任一 + `compose.managed.yaml` | 同上 | 同上 | 追加 `managed-subscriptions` |

- 仅 Gateway 发布宿主机回环端口（`127.0.0.1:<SUBWEB_PORT>:8080`）。SubConverter 基于 [`Dockerfile.subconverter`](../Dockerfile.subconverter) 固化内置策略并以非 root `101:101` 全只读运行，仅通过内部 `subconverter-egress` 网络和受控 CONNECT 访问订阅源。
- 短链启用时，Gateway 经 `shortlink` 访问 Linkvirel，Linkvirel 经 `shortlink-redis` 访问 Redis。关闭短链时不加载 `compose.shortlinks.yaml`，也不读取 SHORT 域名或 Turnstile 私钥。
- 使用分层 `COMPOSE_FILE` 而不是 Compose profile 隐藏必填变量：变量插值先于 profile 选择。
- `subwebctl` 读取发布包自带的 `deploy/images.env` 或 [`deploy/versions.lock.json`](../deploy/versions.lock.json)（以及原生 OCI Registry API 解析的 `--version vX.Y.Z` 不可变 digest），自动写入正确的 `COMPOSE_FILE` 且不替换持久化数据卷。

验证：`npm run verify:locks`、`npm run verify:compose`、`npm run verify:production-readiness` 和 [`npm run verify:integration`](validation/docker-integration.md)。部署步骤见 [Docker 部署](deployment-docker.md)，升级与回滚见 [维护与发布](maintenance.md)。

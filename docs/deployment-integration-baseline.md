# 容器部署合同

以 [`compose.yaml`](../compose.yaml)、[`compose.disabled-short-links.yaml`](../compose.disabled-short-links.yaml) 和它们复用的 [`compose.common-services.yaml`](../compose.common-services.yaml) 为准。历史 SQLite 部署只用于 [v1.2.0 迁移与回滚](rollback-v1.md)，不是当前生产模式。

| 模式 | 服务 | 必需域名 | 短链存储 |
| --- | --- | --- | --- |
| 短链启用 | Gateway、SubConverter、Linkvirel、Redis | APP、API、SHORT | Redis DB `0`，`redis-data` |
| 短链关闭 | Gateway、SubConverter | APP、API | 无 |

- 两种模式中只有 Gateway 发布宿主机回环端口。SubConverter 通过内部 `subconverter-egress` 网络和受控 CONNECT 访问订阅源。
- 短链启用时，Gateway 经 `shortlink` 访问 Linkvirel，Linkvirel 经 `shortlink-redis` 访问 Redis。关闭短链时不读取 SHORT 域名或 Turnstile 私钥。
- 使用独立 Compose 文件，而不是用 Compose profile 隐藏必填变量：变量插值先于 profile 选择。
- `configure.sh` 按 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 生成外部运行时引用；不接受手工覆盖。Gateway 自身作为独立不可变发布输入。`subweb.sh` 选择所需 Compose 文件，不替换持久化数据卷。

验证：`npm run verify:locks`、`npm run verify:compose`、`npm run verify:production-readiness` 和 [`npm run verify:integration`](validation/docker-integration.md)。部署步骤见 [Docker 部署](deployment-docker.md)，升级与回滚见 [维护与发布](maintenance.md)。

# 架构

Subweb 面向外置 TLS 的自托管部署。项目自有的 Go Gateway 与 Request Policy 统一为 Go 1.27 单二进制；前端是 Vue 3 + Vite 静态 SPA（Graphite Studio 深色工作台）；SubConverter 由 [`Dockerfile.subconverter`](../Dockerfile.subconverter) 基于 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 锁定镜像打包为自包含只读容器；短链由独立 Linkvirel 服务写入 Redis DB `0`；运维控制统一由静态 Go CLI `subwebctl` 承担。公网只看到外层 TLS 入口和 Gateway 的 loopback 转发端口。

## 生产服务与分层拓扑

- **两服务模式（仅转换，`compose.yaml`）**：运行 `gateway` 与 `subconverter`。
- **四服务模式（启用短链，`compose.yaml` + `compose.shortlinks.yaml`）**：追加 `linkvirel` 与 `redis`。
- **可选托管订阅（叠加 `compose.managed.yaml`）**：为 `gateway` 挂载独立 `managed-subscriptions` SQLite 命名卷。

| 服务 | 作用 | 运行用户 | 对外发布 |
| --- | --- | --- | --- |
| `gateway` | APP/API/SHORT Host 路由、静态资源、转换策略、限流、短链/托管适配、内部 CONNECT egress | `65532:65532` | 仅 `127.0.0.1:<SUBWEB_PORT>` |
| `subconverter` | 自包含订阅转换执行器（内置本地规则与日志脱敏） | `101:101` | 无 |
| `linkvirel` | 短链创建与解析（可选） | `65532:65532` | 无 |
| `redis` | 短链持久化存储 `redis-data`（可选） | 官方入口降权 | 无 |

启动时 Gateway 先独立就绪，SubConverter 在 Gateway 的健康检查通过后再启动，确保内部 HTTPS CONNECT egress 可用。

## 请求路径

1. 外部 TLS 代理保留请求 Host，将请求转发到 Gateway。
2. Gateway 验证 Host，依 Host 分流至 APP、API 或 SHORT 路由，剥离客户端凭据、Origin 和伪造转发头，重建受信任的客户端身份。
3. `/sub` 请求先经 URL、DNS、响应体上限、超时、并发和 IP 限流校验，再转发至内部 SubConverter。
4. SubConverter 的外部订阅请求仅经 Gateway 内部 `:25502` HTTPS CONNECT listener，授权时单次 DNS 解析并直连已验证公网单播 IP。
5. 短链创建经 Gateway 校验与适配，Turnstile siteverify 走受限 `:25503` CONNECT listener（仅放行 `EGRESS_ALLOWED_HOSTS`）；映射由 Linkvirel 写入 Redis DB `0`。
6. APP 处理 `/short-api/links` 和 `/managed-api/links`；SHORT 仅保留短码跳转，不暴露任何创建或管理接口。

所有容器日志使用 `Asia/Shanghai`，单文件 `10m`、最多 `3` 个文件；敏感 URL、Token、原始 IP 和完整短码不进入日志。

## 网络与权限

- Gateway 连接默认网络和内部 `subconverter-egress`（启用短链时再连内部 `shortlink`）。
- SubConverter 仅连接内部 `subconverter-egress`（`internal: true`），无法绕过 Gateway 直连公网；且全程以非 root `101:101` + `read_only: true` + `cap_drop: [ALL]` 运行，无任何 root bootstrap 或宿主机文件挂载。
- 短链数据保存在 `redis-data` 命名卷，仅由 Redis 挂载；Linkvirel 与 Redis 经 `shortlink-redis` 内部网络通信。
- 短链备份由 `./subwebctl backup` 生成经 `redis-check-rdb` 校验的 Redis RDB 快照，详见 [运维](operations.md)。

## 数据边界

普通转换 URL、转换结果和 Token 不写入数据库；限流 key 使用进程内 HMAC-SHA256 哈希，不记录原始 IP。短链与可选托管订阅属于显式持久化能力，高敏感订阅应优先在本地直接转换或原样导入客户端。

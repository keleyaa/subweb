# 运维

## 日常命令

```sh
./scripts/subweb.sh up
./scripts/subweb.sh status
./scripts/subweb.sh logs gateway subconverter
./scripts/subweb.sh down
```

外部 TLS 反向代理不属于 Compose 运行时，只把保留 Host 的请求转发到 Gateway loopback 端口。`status` 通过 Compose 健康检查确认服务状态。短链启用与关闭使用各自的 Compose 文件，启用时另运行 `linkvirel` 和 `redis`，关闭时仅运行 `gateway` 与 `subconverter`。只有 Gateway 应有宿主机端口。

## 日志

日志使用 `Asia/Shanghai`，json-file 驱动单文件 `10m`、最多 `3` 个文件。日志不应包含原始 IP、订阅 URL、Query、Token、数据库路径或完整短码。

| 服务 | 默认级别 | 说明 |
| --- | --- | --- |
| `gateway` | `info`（`LOG_LEVEL`） | 访问日志只记录路由类别，不记录 Query、订阅 URL、原始 IP 或完整短码 |
| `subconverter` | `info`（入口脚本生成） | 保留首条可恢复出站错误，连续相同错误折叠为计数摘要 |

需要更少输出时把 `LOG_LEVEL` 调到 `warn` 或 `error`，访问日志会一并关闭。访问日志运行在 `info` 且不受限流保护：业务限流覆盖 `/sub`、短链创建和短码解析，静态资源、`404` 和外站 Host 请求都能写日志，因此未认证洪水可以在 `10m × 3` 轮转窗口内挤掉较早的记录。

## 数据与备份

短链映射与到期时间保存在 Linkvirel 的 Redis DB `0` 中，数据落在 `redis-data` 命名卷（AOF；另可生成 RDB 快照）。备份不保存转换历史或结果，但短链映射包含完整目标 URL，可能含订阅地址和 Token。备份、恢复前快照和迁移导出应放在仓库外的受限目录，不进入 Git、Docker 构建上下文或工单。

```sh
./scripts/subweb.sh backup --output /absolute/path/links-$(date -u +%Y%m%dT%H%M%SZ).rdb
./scripts/subweb.sh restore \
  --backup /absolute/path/links-20260101T000000Z.rdb \
  --confirm-stop-writes
```

- 备份通过 `redis-cli --rdb -` 在运行中的 Redis 上生成一致性快照，并用 `redis-check-rdb` 校验；输出文件不可覆盖，同时生成 `.sha256` 与从同一快照读取的 DB 0 `.keys`；输出目录须是权限受限的已存在目录。
- 恢复要求短链启用、备份路径是绝对路径的普通 RDB 文件，并显式确认停止写入。执行前先核对目标 Compose 项目的 Redis 卷并保存独立备份。恢复只接受该项目现有 Redis 容器实际挂载的命名卷；如已执行 `down`、容器不存在，先确认目标与旧卷并重建项目容器，再恢复；恢复脚本会额外保留 `prerestore-<时间戳>` 快照，失败后先检查当前卷和容器状态。
- 恢复会停止 Gateway、Linkvirel 与 Redis，加载 RDB 并重建 AOF。只启动 Redis 核对键数，通过后才放行短链写入。若放行后部分服务启动失败，保留已恢复的数据，检查服务状态，不自动退回旧卷。
- 普通 `./scripts/subweb.sh down` 停止并移除容器和项目网络，不删除命名卷。不要把删除 volume 作为首次故障排查步骤。

## 故障排查

- 短链创建 `503 dependency_unavailable`：确认 `TURNSTILE_SECRET_KEY` 有效，且 `EGRESS_ALLOWED_HOSTS` 包含 `challenges.cloudflare.com`；siteverify 经受限 `:25503` egress 访问，未列出的目标会 fail closed。
- 短链创建 `403 challenge_required` / `challenge_invalid`：检查前端 Turnstile Site Key 与后端的 Secret Key 是否属于同一 Cloudflare 站点，且 `APP_DOMAIN` 与 widget 域名一致。
- 短链解析 `404`：链接已过期或不存在；`SHORT_LINK_TTL_SECONDS` 默认 7776000 秒（90 天）。
- 短链创建 `429 rate_limited`：默认每 IP 10 分钟 20 次、每天 100 次；单实例部署使用进程内计数，重启会清零。
- Redis 启动失败：确认 `redis-data` 卷可写；容器先以 root 完成卷属主初始化，再以 `redis` 用户运行。
- 升级后 SubConverter 行为异常：`upgrade` 按已验证的 SubConverter 镜像摘要选择运行卷，同时保留旧卷。旧部署可能仍使用无摘要后缀的卷或自定义卷名。先核对当前容器实际挂载及模板（`npm run verify:subconverter-runtime`），不要删除旧卷，也不要与短链数据库卷混淆。

## 验证

灾备演练只在没有业务实例的本机 Docker 环境运行，使用锁定 Redis 和预先构建的本地 Gateway 镜像：

```sh
docker build -t subweb:drill .
SUBWEB_DRILL_ISOLATED=1 ./scripts/operations/verify-links-drill.sh
```


`./scripts/verify-unified-stack.sh` 使用真实锁定镜像覆盖：四服务短链拓扑、三 Host 路由、短链创建/解析/过期、Gateway 重启后的持久化、日志密钥泄漏检查，以及两服务关闭短链模式下的转换和刷新。MyUrls 已从运行时移除。从 v1.2.0 升级时，按[再前滚流程](rollback-v1.md#再前滚)将一致的 SQLite 快照导入专用 Redis；从更早的 Redis 栈升级用 `migrate-to-linkvirel.sh --rdb <旧 RDB> --confirm-stop-writes`。回滚与再前滚见 [回滚到 v1.2.0](rollback-v1.md)。

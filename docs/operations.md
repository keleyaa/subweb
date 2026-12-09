# 运维

## 日常命令

```sh
./subwebctl doctor
./subwebctl up
./subwebctl status
./subwebctl logs gateway subconverter
./subwebctl down
```

外部 TLS 反向代理不属于 Compose 运行时，只把保留 Host 的请求转发到 Gateway loopback 端口。`status` 通过 Compose 健康检查确认服务状态。基础层 `compose.yaml` 运行 `gateway` 和 `subconverter`，启用短链时叠加 `compose.shortlinks.yaml` 运行 `linkvirel` 与 `redis`；只有 Gateway 发布宿主机回环端口。

## 日志

日志使用 `Asia/Shanghai`，json-file 驱动单文件 `10m`、最多 `3` 个文件。日志不应包含原始 IP、订阅 URL、Query、Token、数据库路径或完整短码。

| 服务 | 默认级别 | 说明 |
| --- | --- | --- |
| `gateway` | `info`（`LOG_LEVEL`） | 访问日志只记录路由类别，不记录 Query、订阅 URL、原始 IP 或完整短码 |
| `subconverter` | `info`（构建期固化） | 经内置日志过滤器脱敏并折叠连续重复的出站错误 |

需要更少输出时把 `LOG_LEVEL` 调到 `warn` 或 `error`，访问日志会一并关闭。

## 数据与备份

短链映射与到期时间保存在 Linkvirel 的 Redis DB `0` 中，数据落在 `redis-data` 命名卷（AOF；另可生成 RDB 快照）。备份不保存普通转换历史，但短链映射包含完整目标 URL，应存放在仓库外的受限目录（`0700`），不进入 Git、Docker 构建上下文或工单。

```sh
./subwebctl backup --output /var/lib/subweb-backups/links-$(date -u +%Y%m%dT%H%M%SZ).rdb
./subwebctl restore \
  --backup /var/lib/subweb-backups/links-20260101T000000Z.rdb \
  --confirm-stop-writes
```

- 备份通过 `redis-cli --rdb -` 在运行中的 Redis 上生成 Redis RDB 一致性快照，并用 `redis-check-rdb` 校验完整性，同时生成 `.sha256` 校验文件（权限 `0600`）。
- 恢复要求短链启用、备份路径为绝对路径的普通 RDB 文件，并显式传入 `--confirm-stop-writes`。恢复流程校验 SHA-256 与 `redis-check-rdb` 后，依次停止写入方与 Redis、装载 RDB、清理旧 AOF 并重新拉起健康栈。
- `./subwebctl down` 停止并移除容器和项目网络，不删除命名卷。

## 故障排查

- 短链创建 `503 dependency_unavailable`：确认 `TURNSTILE_SECRET_KEY` 有效，且 `EGRESS_ALLOWED_HOSTS` 包含 `challenges.cloudflare.com`；siteverify 经受限 `:25503` egress 访问，未列出的目标会 fail closed。
- 短链创建 `403 challenge_required` / `challenge_invalid`：检查前端 Turnstile Site Key 与后端的 Secret Key 是否属于同一 Cloudflare 站点，且 `APP_DOMAIN` 与 widget 域名一致。
- 短链解析 `404`：链接已过期或不存在；`SHORT_LINK_TTL_SECONDS` 默认 7776000 秒（90 天）。
- 短链创建 `429 rate_limited`：默认每 IP 10 分钟 20 次、每天 100 次；单实例部署使用进程内计数，重启会清零。
- 配置同步告警（`subwebctl doctor`）：若手工修改过 `.env`，重新运行 `./subwebctl init` 即可重新同步 `linkvirel.env` 且保留原密钥。
- SubConverter 升级：由于策略与配置已构建固化在不可变 `subweb-subconverter` 镜像中，不再存在旧 `/base` 命名卷残留问题。

## 验证与迁移

灾备演练只在没有业务实例的本机 Docker 环境运行：

```sh
docker build -t subweb:drill .
SUBWEB_DRILL_ISOLATED=1 ./scripts/operations/verify-links-drill.sh
```

`./scripts/verify-unified-stack.sh` 使用真实锁定镜像覆盖：四服务短链拓扑、三 Host 路由、短链创建/解析/过期、Gateway 重启后的持久化、日志密钥泄漏检查，以及两服务关闭短链模式下的转换和刷新。从 v1.2.0 SQLite 跨版本迁移见 [回滚到 v1.2.0](rollback-v1.md)。

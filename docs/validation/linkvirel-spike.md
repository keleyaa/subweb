# Linkvirel M0 可行性验证记录

- 日期：2026-11-30
- 基线：Subweb `main@5641bec`（`v1.2.0`）；Linkvirel `19de6b4`
- 环境：macOS + Docker Desktop 29.7.2，临时目录 `/tmp/linkvirel-spike`（未改动仓库代码）
- 结论：**有条件通过**。运行时契约、URL 保真、存量 key 与备份通道全部通过；上游镜像的 Trivy 门禁**不通过**，必须使用自建 distroless 镜像，而该镜像的发布方式需要决策（见末节）。

## 1. 运行时拓扑

临时 Compose：`redis` + `linkvirel` + `curl` 探针，两个网络均 `internal: true`，无宿主机端口。

| 项 | 结果 |
| --- | --- |
| 上游镜像 | `docker.io/youshandefeiyang/linkvirel@sha256:011c9d50…d19b7e`，标签 `latest` 与 `sha-19de6b4` 为同一 digest，`revision=19de6b4f96b7…` |
| Redis | 7.4.12 与 8.12.0 均验证；最终建议 8（见 §5） |
| 健康 | `/api/healthz` 200、`/api/readyz` 200 |

## 2. 契约探测（全部通过）

| 用例 | 结果 |
| --- | --- |
| 带 token 创建 | 201，`{"Code":1,"ShortUrl":"https://short.spike.test/spike002"}` |
| 不带 token 创建 | 401 |
| 相同 shortKey 重复创建 | 409 |
| `GET` / `HEAD /code` | 均 302，`Location` 相同，`Cache-Control: no-store` |
| `Host: linkvirel:28765` | `ShortUrl` 使用配置的 `https://short.spike.test/` 前缀 |
| 目标等于 SHORT 域名 | 400（拒绝） |
| 目标为其他域名 | 201 |

## 3. URL 保真（硬门禁，通过）

20 条真实形态 URL，覆盖：嵌套 `url=` 双重编码、`|` 分隔多订阅、中文、emoji、`%2F`、`%20`、`+`、重复 query 参数、`%25%32%46`、接近 4096 字节。

结果：**20/20 逐字节一致**（`Location === longUrl`），同时 20/20 通过 WHATWG 语义比较。未观察到 Linkvirel 重新序列化。

## 4. 存量 key 与 TTL（通过）

- `redis-cli SET legacy_1 <url> NX PXAT 4102444800000` 后，`GET /legacy_1` 返回 302，`PTTL` 保留原到期时刻。
- 永久 key `SET legacyperm <url> NX` 解析 302，`PTTL = -1`。
- 32 位含 `_`/`-` 的 key 解析 302。

结论：SQLite → Redis 的 `SET code url NX [PXAT ms]` 映射可行。

## 5. 内存实测（2 KB URL）

| 数据量 | Redis `used_memory` | Redis RSS | Linkvirel RSS |
| --- | --- | --- | --- |
| 空载 | 1.2 MB | 10.2–10.7 MB | 2.9 MB（上游）/ 7.7 MB（distroless） |
| 10,000 条 | 21.8 MB | 30.9 MB | 3.0 MB |
| 100,000 条 | 206.2 MB | 220.7 MB | 3.1 MB |

预算建议（1 核 1 GB）：`redis mem_limit=320m`、`maxmemory=256mb`、`noeviction`；`linkvirel mem_limit=64m`。按 2 KB URL 估算容量约 12 万条；真实转换链接通常更短，容量更高。写入 100k 条耗时约数十秒，AOF 文件 13 MB（压缩后）。

## 6. 持久化与备份（通过）

- 重启 `redis` 与 `linkvirel` 后，新建与存量 key 均可解析（AOF `everysec`）。
- `redis-cli --rdb -` 输出 13 MB 一致快照到标准输出，`redis-check-rdb` 校验：`RDB looks OK`，100,026 keys、100,024 expires。
- 结论：备份可通过 `--rdb -` 通道完成，无需复制卷内 `dump.rdb`。

## 7. 配置投递（**首选方案失败，采用退路**）

- Compose 内联 `configs.content` + `read_only: true` 被 Docker 拒绝：
  `cannot create config "…" in read-only service: file is the sole supported option`。
- 退路验证通过：宿主机生成 `linkvirel.env`（`0444`），只读绑定到 `/app/.env`，distroless 非 root 可读取。
- 额外发现：二进制默认按 **JSON** 模式启动（会在可执行文件旁生成模板，只读根下失败）。必须以 `--env-file /app/.env` 启动；自建镜像的 `ENTRYPOINT` 已内置该参数。
- 自建镜像需要 `configs` 或绑定文件；生产采用 `configure.sh` 生成 `linkvirel.env`（`10001:10001` 或 `0444`）并在 `install.sh` 中保留。

## 8. 镜像安全（**上游不通过，自建通过**）

| 镜像 | 结果 |
| --- | --- |
| 上游 `linkvirel@sha256:011c9d50…` | **失败：6 HIGH**，均为 Debian 12 基础包可修复项（`CVE-2025-6020` 等） |
| 自建 distroless（Release `v1.0.0` musl 二进制 + `gcr.io/distroless/static-debian12:nonroot`） | **通过：0 findings** |
| `redis:7-alpine`（7.4.12） | 失败：2 HIGH（openssl 3.5.9 修复） |
| `redis:8-alpine`（8.12.0） | **通过：0 findings** |

二进制校验：`Linkvirel-linux-amd64-musl` SHA-256
`e53360fec63fee70bee3e7cfe0bc642cb73cb41c881789e0d3325a7352c158f7`，与 Release `.sha256` 一致；需在构建前 `chmod 755`（下载文件默认不带执行位）。

## 9. 未验证项

- `cargo test --all-targets --locked`：本机无 Rust 工具链，未执行。
- arm64/armv7 自建镜像：仅验证 amd64；Release 提供对应 musl 二进制。
- 100k 条下的解析压测吞吐：仅做功能抽样，未做基准。
- 真实线上规模与主机内存：需 P0 预检输出。

## 10. 阻塞决策

上游镜像无法通过现有 Trivy 门禁（6 个可修复 HIGH），而自建 distroless 镜像已证明可用，但**尚无已发布 digest**，无法写入版本锁。可选路径：

1. 由本仓库发布 `ghcr.io/keleyaa/linkvirel`（多架构，构建时校验 Release SHA-256），锁该 digest。需要一次镜像推送授权。
2. 继续使用上游镜像，并新增 `.trivyignore.linkvirel` 记录 6 个可修复 CVE。与现有“可修复即阻断”策略冲突。
3. 暂停本次重构。

在决策前不进入 M1（版本锁与 Compose）。

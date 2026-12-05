# 配置

生产配置由 `scripts/configure.sh` 管理并写入根目录 `.env`。首次由人安装时，首选不带参数的 `./scripts/subweb.sh install`：它只在交互式终端打开向导，收集并校验域名、短链开关、可选 `TRUSTED_PROXY_CIDR` 和明确的 `vX.Y.Z` Gateway 版本，并在解析为不可变 GHCR manifest digest、显示不含密钥的摘要且收到 `yes` 后才进入既有隐藏密钥流程。显式 `configure.sh` 保留给高级或手动操作。`configure.sh` 在读取标准输入或提示 Turnstile Secret Key 前需要 Node.js 24+ 来校验并生成锁定的 runtime 镜像设置；缺少或版本过低时先修复该前置条件。文件应为权限 `0600` 的普通文件，不应提交到 Git。Compose 会根据 `SHORT_LINKS_ENABLED` 选择生产入口：启用时使用 `compose.yaml`，关闭时使用 `compose.disabled-short-links.yaml`；两者都通过 `compose.common-services.yaml` 复用 Gateway 与 SubConverter 的公共服务合同。重复执行 `configure.sh` 会重写它校验的部署输入（域名、开关、Gateway 发布镜像、Turnstile 与密钥）以及从 `deploy/versions.lock.json` 生成的外部 runtime 镜像；`.env` 中其他键（`LOG_LEVEL`、转换调优、`EGRESS_ALLOWED_HOSTS`、`SHORT_LINK_TTL_SECONDS` 等）会原样保留。

## 必填配置

| 变量 | 启用短链 | 关闭短链 | 说明 |
| --- | --- | --- | --- |
| `APP_DOMAIN` | 必填 | 必填 | APP Host，必须是 ASCII hostname |
| `API_DOMAIN` | 必填 | 必填 | API Host，必须与 APP 不同 |
| `SHORT_DOMAIN` | 必填 | 不需要 | SHORT Host，必须与其他域名不同 |
| `API_URL` | 必填 | 必填 | HTTPS 公网 API URL，或本地 loopback HTTP URL |
| `SHORT_LINKS_ENABLED` | `true` | `false` | 只接受 `true` 或 `false` |
| `CUSTOM_BACKEND_ENABLED` | `true/false` | `true/false` | 关闭时前端强制使用默认 API URL |
| `IP_HASH_SECRET` | 必填 | 不需要 | 64 个十六进制字符，用于 IP HMAC |
| `TURNSTILE_SITE_KEY` | 必填 | 不需要 | 前端公共 challenge key |
| `TURNSTILE_SECRET_KEY` | 必填 | 不需要 | 服务端 challenge 校验 key |
| `LINKVIREL_UPSTREAM` | `http://linkvirel:28765` | 由 Compose 固定 | Gateway 访问 Linkvirel 的私有地址 |
| `LINKVIREL_API_TOKEN` | 自动生成 | 不需要 | Gateway 与 Linkvirel 共享的 API Token |
| `SHORTLINK_REDIS_PASSWORD` | 自动生成 | 不需要 | Redis `requirepass` 与 Linkvirel 连接密码 |
| `SHORT_LINK_TTL_SECONDS` | `7776000` | 不需要 | 短链有效期，默认 90 天 |
| `SHORT_LINK_CREATE_LIMIT_10M` | `20` | 不需要 | 每 IP 10 分钟创建上限 |
| `SHORT_LINK_DAILY_LIMIT` | `100` | 不需要 | 每 IP 每日创建上限 |
| `SHORT_LINK_RESOLVE_LIMIT_10S` | `600` | 不需要 | 每 IP 10 秒解析上限 |

## 获取 Turnstile 密钥

登录 [Cloudflare Dashboard 的 Turnstile 页面](https://developers.cloudflare.com/turnstile/get-started/widget-management/dashboard/)，选择 **Add widget** 创建 Widget。Hostname 填写 `APP_DOMAIN`；挑战只在创建短链时触发，SHORT 解析不承载验证组件。创建后复制 Site Key 和 Secret Key。

在首次安装向导中，只有选择启用短链才会询问 SHORT 域名和 `--turnstile-site-key` 对应的 Site Key；确认部署后，既有交互式流程会隐藏提示输入 Secret Key，并将两者写入根目录 `.env`（权限 `0600`）。CI 或非交互环境使用 `--turnstile-secret-key-stdin` 通过标准输入传入 Secret Key。Site Key 会出现在前端运行时配置中，Secret Key 只能保留在服务端，不能提交到 Git、写入镜像或放入日志。

Gateway 负责短链路由与校验，Linkvirel 负责存储：创建返回的地址固定为 `https://${SHORT_DOMAIN}/<code>`，Turnstile 校验固定使用 `APP_DOMAIN` 作为 hostname。映射与到期时间由 Linkvirel 存储于 Redis DB `0`，Gateway 仍按 Host 隔离路由，不给 SHORT Host 暴露创建或管理 API。

## Gateway 策略

以下变量用于统一 Gateway 的 `/sub` 请求策略：

```dotenv
LOG_LEVEL=info
CONVERSION_RATE_LIMIT=10
CONVERSION_RATE_WINDOW_SECONDS=60
CONVERSION_MAX_REQUEST_BYTES=16384
CONVERSION_MAX_RESPONSE_BYTES=8388608
CONVERSION_REQUEST_TIMEOUT_MS=10000
CONVERSION_DNS_TIMEOUT_MS=2000
CONVERSION_EGRESS_CONNECT_TIMEOUT_MS=5000
CONVERSION_MAX_CONCURRENCY=4
CONVERSION_MAX_CONCURRENCY_PER_IP=2
```

Gateway 对远程 URL 只允许 HTTPS，或 loopback host 上的 HTTP；解析结果必须是 public-unicast 地址，拒绝私网、特殊用途、scoped IPv6、DNS rebinding 和非 `443` CONNECT 目标。超时、响应大小、并发和限流限制必须是有限正整数，错误时 fail closed。`CONVERSION_MAX_CONCURRENCY` 是全部客户端共享的槽位总数，`CONVERSION_MAX_CONCURRENCY_PER_IP` 限制单个客户端可以同时占用的槽位，避免一个调用方占满全部共享槽位；受限时返回 `429 concurrency_limited`。

`LOG_LEVEL` 接受 `debug`、`info`、`warn`、`error`，默认 `info`。`info` 为每个请求写一行访问日志（路由类别、状态、耗时），但跳过 `/healthz` 与 `/readyz` 健康探测；`warn` 及以上只保留失败与警告，访问日志随之关闭。各级别都不会记录 Query、订阅 URL、原始 IP 或完整短码。

## 内部 egress 监听

Gateway 运行两个内部 CONNECT 监听，二者都不发布宿主机端口：

| 监听 | 默认地址 | 允许的目标 | 使用方 |
| --- | --- | --- | --- |
| 订阅 egress | `0.0.0.0:25502` | 任意已解析 public-unicast 的 `:443` 目标 | SubConverter 拉取订阅与远程配置 |
| 受限 egress | `0.0.0.0:25503` | 仅 `EGRESS_ALLOWED_HOSTS` 列出的 hostname | 短链创建的 Turnstile siteverify |

`EGRESS_ALLOWED_HOSTS` 默认是 `challenges.cloudflare.com`，用逗号分隔，最多 16 个 hostname。Gateway 通过该受限监听访问 Cloudflare；移除 `challenges.cloudflare.com` 会使创建挑战在验证阶段返回 `503 dependency_unavailable`。受限监听只在 `SHORT_LINKS_ENABLED=true` 时启动。

`:25503` 只供 Gateway 的 Turnstile 校验使用：其他服务的代理变量不得指向它，也不要通过 Compose 端口映射或外层代理把这两个内部端口发布到宿主机。

## 日志级别

生产环境使用 `LOG_LEVEL=warn` 或 `error` 减少正常请求噪音。临时排查时可设为 `debug`，完成后恢复；不要长期启用 debug/trace 级别。

## 代理与镜像

`TRUSTED_PROXY_CIDR` 只应配置外层反向代理的确切来源 CIDR。没有可信代理时不要填写；`configure.sh` 入口当前只接受 IPv4 CIDR。Gateway 仅在 socket peer 命中该 CIDR 时信任 `X-Forwarded-For`/`X-Real-IP`；可信链从右向左取首个非可信地址作为限流和上游身份，其他连接始终使用 socket peer。因此外层代理后未配置该项时，所有请求共享同一个 socket peer 身份，`CONVERSION_MAX_CONCURRENCY_PER_IP` 会取代 `CONVERSION_MAX_CONCURRENCY` 成为实际并发上限（默认 `2`）。`scripts/runtime-image-contract.mjs` 先校验 [版本锁](../deploy/versions.lock.json)，再生成 `LINKVIREL_IMAGE`、`REDIS_IMAGE` 与 `SUBCONVERTER_IMAGE`；Compose 只接受这些受管值，不接受手工覆盖。`SUBWEB_IMAGE` 是单独的 Gateway release 输入：自动化可通过 `--version vX.Y.Z` 仅通过 GHCR 解析其不可变 manifest digest。`--image` 是直接传入的、与 registry 无关的不可变 digest 镜像输入；Docker Hub 与 GHCR 的 release digest 是等价的直接来源，例如 `--image ghcr.io/keleyaa/subweb@sha256:<digest>`。`--version` 与 `--image` 互斥，运行时不保存发布版本 tag，`--image` 不接收 `latest` 或发布版本 tag。回滚 Gateway 时保持 `redis-data` 卷不变；从 v3 回滚到 v1.2.0 属于跨存储迁移，参见[回滚与再前滚](rollback-v1.md)。

## 运行时前端配置

Gateway 提供不缓存的 `/conf/config.js`。它只公开非敏感配置，包括 `apiUrl`、`shortLinksEnabled`、`customBackendEnabled` 和可公开的 `turnstileSiteKey`。前端优先读取 `window.__SUBWEB_CONFIG__`，并兼容旧的 `window.config` 别名。Turnstile secret、IP hash secret、上游地址和 Token 永远不能进入该文件。

## 修改配置

```sh
./scripts/configure.sh --help
./scripts/validate-compose.sh
./scripts/subweb.sh verify
```

修改 feature flag 后必须重新运行配置、Compose 验证和对应 profile 的启动检查。禁用短链时不要只删除 `SHORT_DOMAIN` 后继续使用 `compose.yaml`；必须使用显式 disabled Compose 文件。

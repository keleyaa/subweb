# 配置

生产配置由 `./subwebctl init` 管理并写入 `.env`（权限 `0600` 的普通非符号链接文件，切勿提交到 Git）。`subwebctl` 复用 Gateway 自身的 Go 配置校验逻辑，自动根据开关写入正确的 `COMPOSE_FILE`（基础层 `compose.yaml`、短链层 `compose.shortlinks.yaml`、可选托管层 `compose.managed.yaml`）。重复执行 `subwebctl init` 默认保留已生成的 64 位内部密钥，除非显式传入 `--rotate-secrets`。

## 必填与核心配置

| 变量 | 启用短链 | 关闭短链 | 说明 |
| --- | --- | --- | --- |
| `COMPOSE_FILE` | `compose.yaml:compose.shortlinks.yaml` | `compose.yaml` | 由 `subwebctl init` 自动维护，启用托管时追加 `:compose.managed.yaml` |
| `APP_DOMAIN` | 必填 | 必填 | APP Host，必须是 ASCII hostname |
| `API_DOMAIN` | 必填 | 必填 | API Host，必须与 APP 不同 |
| `SHORT_DOMAIN` | 必填 | 不需要 | SHORT Host，必须与其他域名不同 |
| `API_URL` | 必填 | 必填 | HTTPS 公网 API URL，或本地 loopback HTTP URL |
| `SHORT_LINKS_ENABLED` | `true` | `false` | 只接受 `true` 或 `false` |
| `CUSTOM_BACKEND_ENABLED` | `true/false` | `true/false` | 关闭时前端强制使用默认 API URL |
| `IP_HASH_SECRET` | 自动生成 | 不需要 | 64 位十六进制字符，用于 IP HMAC |
| `TURNSTILE_SITE_KEY` | 必填 | 不需要 | 前端公共 challenge key |
| `TURNSTILE_SECRET_KEY` | 必填 | 不需要 | 服务端 challenge 校验 key |
| `LINKVIREL_API_TOKEN` | 自动生成 | 不需要 | Gateway 与 Linkvirel 共享的 64 位 API Token |
| `SHORTLINK_REDIS_PASSWORD` | 自动生成 | 不需要 | Redis `requirepass` 与 Linkvirel 连接密码 |
| `SHORT_LINK_TTL_SECONDS` | `7776000` | 不需要 | 短链有效期，默认 90 天 |
| `MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN` | 可选（自动生成） | 可选（自动生成） | 启用托管订阅时的 64 位发布令牌 |
| `MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS` | `false` | `false` | 是否允许托管订阅按需缓存快照 |

## 获取 Turnstile 密钥

登录 [Cloudflare Dashboard 的 Turnstile 页面](https://developers.cloudflare.com/turnstile/get-started/widget-management/dashboard/)，选择 **Add widget** 创建 Widget，Hostname 填写 `APP_DOMAIN`。挑战仅在创建短链时触发，SHORT 跳转不承载验证组件。

在交互式 `./subwebctl init` 中，仅启用短链时才询问 SHORT 域名和 Turnstile Site Key，确认后通过隐藏终端输入读取 Secret Key；自动化环境通过 `--turnstile-secret-key-stdin` 从标准输入传入。Site Key 公开给前端，Secret Key 仅保留在服务端，不能提交到 Git、写入镜像或放入日志。

## Gateway 策略与日志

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

- Gateway 对远程 URL 仅允许 HTTPS（或 loopback HTTP）；DNS 只解析一次，拒绝私网、loopback、link-local、特殊用途和 rebinding 地址；CONNECT 仅放行 `:443`。
- `LOG_LEVEL` 支持 `debug`、`info`、`warn`、`error`（默认 `info`，跳过 `/healthz` 和 `/readyz` 健康探测；生产可用 `warn` 或 `error` 降噪）。所有级别均不记录 Query、订阅 URL、原始 IP 或完整短码。

## 内部 egress 监听

Gateway 运行两个内部 CONNECT 监听，均不发布宿主机端口：

| 监听 | 默认地址 | 允许目标 | 使用方 |
| --- | --- | --- | --- |
| 订阅 egress | `0.0.0.0:25502` | 任意已验证 public-unicast `:443` | SubConverter 拉取订阅与远程配置 |
| 受限 egress | `0.0.0.0:25503` | 仅 `EGRESS_ALLOWED_HOSTS`（默认 `challenges.cloudflare.com`） | 短链创建的 Turnstile siteverify |

## 代理与不可变镜像

`TRUSTED_PROXY_CIDR` 只应配置外层反向代理的确切来源 CIDR。Gateway 仅在 TCP peer 命中该 CIDR 时信任 `X-Forwarded-For` / `X-Real-IP`，否则使用 socket peer。

外部依赖版本由 [版本锁](../deploy/versions.lock.json) 和 `scripts/runtime-image-contract.mjs` 统一锁定，不接受手工覆盖。`SUBWEB_IMAGE` 与 `SUBCONVERTER_IMAGE` 为不可变 release 镜像引用：

- `--version vX.Y.Z` 仅通过 GHCR 原生 OCI API 解析为不可变 manifest digest；
- `--image` 是直接传入的、与 registry 无关的不可变 digest 镜像输入（Docker Hub 与 GHCR 的 release digest 是等价的直接来源）；
- `--version` 与 `--image` 互斥，不接受 `latest` 或可变 tag；升级与回滚均保持 `redis-data` 卷不变。跨存储回滚到 v1.2.0 见 [回滚与再前滚](rollback-v1.md)。

## 运行时前端配置

Gateway 提供不缓存的 `/conf/config.js`，仅公开非敏感运行时开关：`apiUrl`、`shortLinksEnabled`、`customBackendEnabled`、`turnstileSiteKey`、`managedLinksEnabled`、`managedSnapshotsEnabled`。前端优先读取 `window.__SUBWEB_CONFIG__`。所有服务端密钥、上游地址与 Token 均不进入该文件。

## 修改配置后自检

```sh
./subwebctl doctor
./subwebctl verify
```

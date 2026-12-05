# Docker 部署

Docker 生产部署由公共服务合同 [`compose.common-services.yaml`](../compose.common-services.yaml) 和两个显式入口组合：启用短链使用 [`compose.yaml`](../compose.yaml)，关闭短链使用 [`compose.disabled-short-links.yaml`](../compose.disabled-short-links.yaml)。Gateway 是项目自有的 Go 单二进制，负责 Host 路由、静态资源、转换请求策略、限流、短链 API 适配和内部 HTTPS CONNECT egress。SubConverter 作为独立服务运行。

公网部署必须在外层 HTTPS 代理启用认证（例如 Cloudflare Access、VPN 或 Basic Auth），并且不要直接把容器端口发布到公网。若不需要短链，应关闭短链；短链目标会按 TTL 由 Linkvirel 写入 Redis DB `0`，持有码即可访问。

## 1. 首次交互式安装

```sh
git clone https://github.com/keleyaa/subweb.git
cd subweb
./scripts/subweb.sh install
```

不带参数的 `./scripts/subweb.sh install` 只在交互式终端打开安装向导。它依次询问 APP 域名、API 域名、是否启用短链；仅启用短链时询问 SHORT 域名和 Turnstile Site Key；随后可选填 `TRUSTED_PROXY_CIDR`，并要求明确输入 Gateway 发布版本 `vX.Y.Z`。

向导先将该版本解析为不可变 GHCR manifest digest，再展示不含 Turnstile Secret Key 的确认摘要；只接受 `yes` 才会继续。仅启用短链时，确认后才通过既有隐藏输入流程获取 Turnstile Secret Key；随后生成权限为 `0600` 的 `.env`、校验 Compose、拉取镜像并等待服务健康。不会使用 `latest`，也没有隐式版本选择。

启用短链时，Turnstile Site Key 与 Secret Key 必须由部署者提供。默认值为 `SHORT_LINKS_ENABLED=true` 与 `CUSTOM_BACKEND_ENABLED=true`；IP 哈希密钥由脚本生成或保留已有值，除非显式要求轮换，不要在部署过程中更换它。`configure.sh` 同时从 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 生成 SubConverter、Linkvirel 和 Redis 的镜像引用。

## 2. 日常管理

安装命令已拉取镜像并等待健康，不必再执行 `verify` 或 `up`。仅在需要单独核对部署配置时运行 `./scripts/subweb.sh verify`。日常从部署目录使用：

```sh
./scripts/subweb.sh status
./scripts/subweb.sh logs gateway
./scripts/subweb.sh up     # 已停机时重新启动
```

安装向导需要 Docker Compose、Node.js 24+、Buildx 和 GitHub CLI（`gh`）；自动化中也可通过已经核验的 `--image` 输入跳过版本解析。当需要直接使用 Compose 时，必须保留工作目录中的公共 Compose 文件、绑定挂载文件和生成配置，并用 `-f` 选择正确模式；日常推荐脚本自动选择。不要并行运行会改动同一项目的 Compose 命令与部署脚本。

启用短链时 Compose 运行 `gateway`、`subconverter`、`linkvirel`、`redis` 四个服务。只有 Gateway 发布宿主机端口，且端口绑定 `127.0.0.1`。短链数据保存在仅由 Redis 挂载的 `redis-data` 卷中。

启动依赖会先等待 Gateway（包括内部 `:25502` 订阅 egress 监听，以及启用短链时的 `:25503` 受限 egress 监听）健康，再启动 SubConverter，以避免代理尚未就绪时产生启动告警。

## 3. 外层 TLS

短链启用时外层反向代理转发 `APP_DOMAIN`、`API_DOMAIN` 和 `SHORT_DOMAIN` 到 `http://127.0.0.1:<SUBWEB_PORT>`：

- `APP_DOMAIN`：前端和 APP 短链管理接口
- `API_DOMAIN`：转换 API
- `SHORT_DOMAIN`：短码跳转

短链关闭时不设置 `SHORT_DOMAIN` 或短链路由，外层反向代理只转发 `APP_DOMAIN` 和 `API_DOMAIN` 到 `http://127.0.0.1:<SUBWEB_PORT>`。外层代理负责证书、TLS、HSTS 和公网 DNS。必须保留 Host，并按部署者实际代理地址配置 `TRUSTED_PROXY_CIDR`；`configure.sh` 的部署入口接受精确 IPv4 CIDR，不要把任意公网 IPv4 网段配置为可信代理。Gateway 仅在 TCP peer 命中该 CIDR 时信任 `X-Forwarded-For`/`X-Real-IP`，并使用代理链中最右侧的非可信地址作为客户端身份；否则只使用 socket peer。可参考 [外部 TLS 反向代理示例](deployment-nginx.md)，但示例不是项目运行时。反代生效后，用合成订阅通过实际 HTTPS API 域名做一次转换；启用短链时再检查创建和跳转。`npm run verify:integration` 只验证隔离测试栈，不替代入口验收。

## 4. 关闭短链

在首次安装向导中选择 `false` 时，向导不会询问 SHORT 域名、Turnstile Site Key 或 Secret Key，也不会启用短链存储。此 profile 使用 [`compose.disabled-short-links.yaml`](../compose.disabled-short-links.yaml)，只运行 `gateway` 和 `subconverter`；`/short-api/links` 和 APP 短码路径不可用，普通转换仍可用。

现有显式配置方式保留给高级或手动操作：

```sh
./scripts/configure.sh \
  --short-links-enabled false \
  --app-domain app.example.com \
  --api-domain api.example.com
./scripts/subweb.sh up
```

## 5. 自动化与预构建镜像

CI 或其他非交互环境必须明确提供 Gateway 输入。`--version vX.Y.Z` 仅通过 GHCR 在配置和部署前解析为不可变 manifest digest；版本 tag 不会直接写入运行时配置。`--image` 是直接传入的、与 registry 无关的不可变 digest 镜像输入；Docker Hub 与 GHCR 的 release digest 是等价的直接来源，例如 `--image ghcr.io/keleyaa/subweb@sha256:<digest>`。`--version` 与 `--image` 互斥。不要将 `latest` 或发布版本 tag 传给 `--image`。

启用短链时，Turnstile Secret Key 必须通过 `--turnstile-secret-key-stdin` 管道传入：

```sh
printf '%s\n' "$TURNSTILE_SECRET_KEY" | ./scripts/subweb.sh install \
  --app-domain app.example.com \
  --api-domain api.example.com \
  --short-links-enabled true \
  --short-domain short.example.com \
  --turnstile-site-key "$TURNSTILE_SITE_KEY" \
  --turnstile-secret-key-stdin \
  --version vX.Y.Z
```

SubConverter 的锁定版本、平台 digest 与来源只从 [版本锁](../deploy/versions.lock.json) 的 runtime-image contract 派生，不能手工覆盖。`scripts/runtime-image-contract.mjs` 为 Compose、部署和 release rollback 生成同一组不可变引用。推送匹配 `vX.Y.Z` 的 Git tag 会自动触发 Docker release workflow；也可以通过 `workflow_dispatch` 的 `version` 输入手动补跑已有 tag。普通分支推送和 Pull Request 不会触发该工作流。

不要执行 `cat .env`。

生产命令要求 `.env` 是权限 `0600` 的普通文件，且不能是符号链接。`./scripts/subweb.sh down` 停止服务并移除容器，不使用 `--volumes`；启动或升级失败不会自动重置短链数据库。备份使用 Redis RDB 一致性快照；恢复必须显式确认停止写入。

## 6. 升级、备份与恢复

准备目标 release 对应的 checkout 和版本锁，保留现有部署目录及 Compose 项目标识。启用短链时先备份 Redis，再升级：

```sh
./scripts/subweb.sh backup --output /absolute/path/backup.rdb  # 仅短链模式
./scripts/subweb.sh upgrade --version vX.Y.Z
./scripts/subweb.sh status
```

自动化可用 `upgrade --image repository@sha256:<digest>`；不带参数则保留当前 Gateway 镜像引用，仅应用当前版本锁。升级内置配置校验、拉取、健康等待和 SubConverter 运行卷检查，通过后原子保存 `.env`。若启动或验证失败，会尝试用原环境重新应用 Compose；不会删除卷或回滚 Redis 数据，不能替代备份。若自动回退失败，保留原配置、镜像和数据，参考 [维护与发布](maintenance.md#备份与升级顺序) 处理。Redis 镜像跨版本变更前需核对数据兼容性。

SubConverter 的 `/base` 运行卷按项目名与镜像 digest 选择；新镜像使用自己的配置卷，老卷保留。已有安装第一次使用这个流程会离开旧布局；有自行维护的 `/base` 文件时，先核对并另行备份、迁移所需配置。不要删除 `redis-data`。

`./scripts/subweb.sh restore` 仅在短链启用时可用，需要校验备份并显式确认停止写入，详见 [短链运维](operations.md#数据与备份)。备份目录须提前创建且不授予组或其他用户权限。启用短链时，`configure.sh` 还生成包含 Redis 密码与 API Token 的 `linkvirel.env`；文件会绑定挂载给非 root 容器，宿主机的上级目录必须限制其他账户访问。不要将 `.env`、`linkvirel.env`、备份文件、IP 哈希密钥、Turnstile 私钥或完整短码放入日志、Issue 或截图。

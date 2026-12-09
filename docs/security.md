# 安全边界

## 部署边界

Subweb 不管理公网 TLS。部署者的外层反向代理负责证书、TLS、HSTS、DNS 和 80/443 端口，并将保留 Host 的请求转发到 Gateway loopback 端口。Gateway 是唯一发布宿主机端口的 Compose 服务；SubConverter 不发布端口。

默认生产短链 profile 使用四个服务：Gateway、Linkvirel、Redis 与 SubConverter；外部镜像和运行时版本均由版本锁定合同约束。短链由 Linkvirel 写入 Redis DB `0`，Gateway 只保留适配层。关闭短链时使用显式的两服务 profile。生产部署仅支持多容器 Compose；策略和 egress 由 Go Gateway 统一实现。

## 外部订阅

订阅 URL 是敏感数据。普通转换和体检只在内存中处理它，不写入 Gateway 日志、SubConverter 过滤日志、配置文件或数据库；显式发行短链或托管订阅会持久化目标参数。主机 root、容器管理员或已取得进程执行权限的攻击者仍可能读取运行时内存、系统调用信息及已持久化的数据。

生产入口必须由部署者在 TLS 反向代理层启用认证或网络准入（Cloudflare Access、VPN、Basic Auth 等）。不要把一个共享访问令牌硬编码到前端：浏览器端令牌对访问者可见，不能解决匿名滥用或订阅保密问题。

`/sub` 请求受到以下 SSRF 和请求策略约束：

- 请求体上限 `16 KiB`，上游响应上限 `8 MiB`。
- 总请求超时 `10 s`，DNS 与 CONNECT 各有独立有限上限。
- 并发上限为 `4`，其中单个客户端最多占用 `2` 个槽位；转换与短链限流状态保存在进程内计数器。
- URL 必须具有合法 host；HTTP 只允许 loopback，公网请求必须使用 HTTPS。
- DNS 只解析一次，并拒绝私网、loopback、link-local、特殊用途、scoped IPv6 和 rebinding 地址。
- CONNECT 只允许 `:443`，授权证据一次性使用，连接直接拨打已验证 IP。订阅 egress 与受限 egress 是两个独立监听：短链 Turnstile 校验只能通过受限监听访问 `EGRESS_ALLOWED_HOSTS` 中列出的 hostname，SubConverter 才拥有订阅所需的通用 `:443` 通道。
- SubConverter 只在内部 egress 网络中运行，不能直接访问公网。

网页的「检查订阅」仅主动请求默认 API，不请求自定义后端，不发送浏览器凭据，不跟随重定向。`GET /sub` 只向配置的 HTTPS APP origin 授予跨域读取权限，不改变出站校验。若外层入口需要浏览器凭据，请用客户端或受信任的本地工具验证。

策略错误必须 fail closed。依赖请求会移除 `Authorization`、`Proxy-Authorization`、`Cookie`、`Origin` 和客户端自带的 `X-Forwarded-*`/`X-Real-IP`，只使用 Gateway 重建的身份头。

浏览器生成客户端直拉配置时，不请求源站、转换后端或短链服务。显式下载的本地配置包含原订阅 URL（可能含令牌）；不要分享配置文件。导入后由客户端决定 DNS、路由和重定向，Subweb 不验证目标解析到的地址或来源格式。

## 短链

APP 与 SHORT 由同一个 Gateway 处理：APP 提供创建，APP/SHORT 均保留短码跳转；创建和管理 API 不通过 SHORT Host 暴露。短链映射保存在 Linkvirel 管理的 Redis `redis-data` 卷中，Redis 与 Linkvirel 都不发布宿主机端口。创建返回地址使用 SHORT 域名，Turnstile hostname 校验使用 APP 域名。解析只有限流，没有解析挑战。

短链目标按 TTL 保存；短链属于持有即可访问的数据。短码、Token、订阅 URL 和完整 IP 不应进入日志、截图或 Issue。上游兼容错误只在 Gateway 的适配层中映射为允许的错误和 challenge/retry 元数据。

创建挑战需要的唯一外部依赖是 Cloudflare Turnstile siteverify，它经 Gateway 的受限 `:25503` CONNECT 监听访问 `EGRESS_ALLOWED_HOSTS` 中列出的 hostname；不在列表中的目标会在 DNS 解析前被拒绝。siteverify 不可达时校验 fail closed，返回 `503 dependency_unavailable`，不会放行创建。

高敏感订阅不应主动发行短链或托管链接。托管链接单独启用、由发布令牌鉴权，访问令牌和管理令牌不可互换。快照默认不写入，只有部署者和创建者都启用才保存。转换参数、托管地址、管理令牌和快照都不应进入日志、截图或 Issue。详见[可选托管订阅](deployment-docker.md#7-可选托管订阅链接)。

## 容器与密钥

多容器生产 profile 的所有服务启用只读 root filesystem、`cap_drop: ALL` 和 `no-new-privileges`；Gateway、自包含 SubConverter（`101:101`）与 Linkvirel 全程直接以非 root 用户运行并清除有效 capability，无宿主机配置绑定挂载。

`IP_HASH_SECRET`、`LINKVIREL_API_TOKEN`、`SHORTLINK_REDIS_PASSWORD` 均由 `subwebctl init` 生成并校验；Redis 短链备份通过 `subwebctl backup` 采集 RDB 一致性快照并经 `redis-check-rdb` 校验。不要执行 `cat .env`、在 CI 日志打印环境变量，或把 Turnstile secret 写入 public runtime config。

## 日志与上游责任

容器日志限制为 `10m`、最多 `3` 个文件，时区为 `Asia/Shanghai`。Gateway 访问日志只记录 `request_id`、host 类别（app/api/short）、方法、路由类别、状态和耗时，不记录 Query、订阅 URL、原始 IP、客户端请求头或完整短码，并跳过 `/healthz`、`/readyz` 健康探测；SubConverter 日志过滤敏感 URL、Query、Token、IP 和短码，并丢弃健康探测行。浏览器从转换结果中得到的 `proxy-providers` URL 由最终客户端直接访问，不经过本服务的 egress；用户必须理解这是客户端边界。

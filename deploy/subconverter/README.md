# SubConverter 运行时合同

Subweb 基于锁定的 SubConverter-Extended 镜像构建自包含的 [`Dockerfile.subconverter`](../../Dockerfile.subconverter) 包装镜像，作为独立容器运行。生产 Compose 不直接发布 SubConverter 端口，服务只加入内部 `subconverter-egress` 网络，并通过环境代理将外部订阅请求交给 Gateway 的 HTTPS CONNECT listener。构建期将 `proxy_subscription` 固定为 `SYSTEM`；上游模板默认的 `NONE` 会忽略 `HTTPS_PROXY` 并尝试直连。

## 镜像与内置默认分流

上游基础镜像、tag、manifest digest 和平台 digest 由 [`../../deploy/versions.lock.json`](../../deploy/versions.lock.json) 锁定。不要使用 `latest` 或未验证的镜像覆盖。Gateway 将请求限制为允许的 URL、已验证 public-unicast 地址和 `:443` CONNECT；SubConverter 不应拥有绕过该边界的公网网络。

SubConverter 的 `MANAGED_CONFIG_PREFIX` 指向 Gateway 的 API URL。[`policy/`](policy/)、`gai.conf`、`passwd`、`group` 以及日志监督与脱敏过滤器均在构建 `Dockerfile.subconverter` 时直接写入镜像，并在构建期生成只读 `/base/pref.subweb.toml`（指向 `/base/base/subweb/default.ini`），彻底消除宿主机文件挂载与旧命名卷漂移：

- **默认分流边界**：内置 `default.ini`（23 个策略组定义、27 条内联规则与各客户端本地模板）在转换时不下载第三方在线规则库，不引入样例节点，也不转发用户凭据到规则服务；完整配置按客户端输出原生规则和兜底策略，节点订阅仅返回节点列表。
- 显式选择的 `config=` 仍按请求传入，并继续经过 Gateway 的出口策略。未指定 `config=` 时，转换器根据目标客户端自动使用内置本地模板。

## 客户端目标格式

前端只暴露锁定后端实际接受、且对混合协议订阅不会必然报错的 target：

| target | 客户端 | 输出 |
| --- | --- | --- |
| `clash` | Mihomo / Clash | Clash/Mihomo YAML 或 proxy-provider |
| `stash` | Stash | 独立 Stash YAML |
| `surge&ver=6` | Surge 6 | Surge managed config |
| `quanx` | Quantumult X | Quantumult X 配置 |
| `loon` | Loon | Loon 配置 |
| `singbox` | Sing-box | Sing-box JSON |
| `surfboard` | Surfboard | Surfboard managed config |
| `shadowrocket` | Shadowrocket | Base64 分享链接订阅 |
| `v2rayn` | v2rayN | Base64 分享链接订阅 |
| `v2rayng` | v2rayNG | Base64 分享链接订阅 |
| `mixed` | 通用分享链接 | Base64 分享链接订阅 |

兼容项为 `clashr`、`quan` 与 `surge&ver=4`。`ss`、`ssr`、`v2ray`、`vless`、`trojan`、`hysteria2` 属于协议专用 target：订阅中没有对应协议时后端返回 `400`，因此不作为普通客户端格式暴露。

Surge 必须保留 `target=surge&ver=6` 的两个参数，不能把整个值编码成 `surge%26ver%3D6`。构建期配置禁用 `surge_policy_path` 和 `surfboard_policy_path`，由后端解析远程源并内联节点，避免将不兼容的源 URL 直接交给客户端。两者仍通过受管配置 URL 拉取转换结果。

## 权限与只读运行时

由于配置与策略全部固化在 `Dockerfile.subconverter` 镜像中，容器全程直接以 `USER 101:101` 运行，无需任何 root bootstrap 或 Linux capability（`cap_drop: [ALL]`、无 `cap_add`、`no-new-privileges:true`）。

运行时 root filesystem 完全只读，仅挂载 `/run/subconverter` 受限 tmpfs 供日志 supervisor 使用。日志经 supervisor 和 awk filter 脱敏，不得包含原始订阅 URL、Query、Token、IP 或完整短码。

## 健康检查与升级

```sh
./subwebctl status
```

健康检查请求容器内的 `/healthz`。由于不再使用可写 `/base` 命名卷，升级 `subweb-subconverter` 不可变镜像即原子切换全部内置模板与配置，不会产生旧卷配置残留；升级过程中亦不触碰短链使用的 `redis-data` 卷。

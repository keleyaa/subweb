# SubConverter 运行时合同

Subweb 将锁定的 SubConverter-Extended 镜像作为独立服务运行。生产 Compose 不直接发布 SubConverter 端口，服务只加入内部 `subconverter-egress` 网络，并通过环境代理将外部订阅请求交给 Gateway 的 HTTPS CONNECT listener。启动脚本将 `proxy_subscription` 固定为 `SYSTEM`；上游模板默认的 `NONE` 会忽略 `HTTPS_PROXY` 并尝试直连。

## 镜像与配置

镜像、tag、manifest digest 和平台 digest 由 [`../../deploy/versions.lock.json`](../../deploy/versions.lock.json) 锁定。不要使用 `latest` 或未验证的镜像覆盖。Gateway 将请求限制为允许的 URL、已验证 public-unicast 地址和 `:443` CONNECT；SubConverter 不应拥有绕过该边界的公网网络。

SubConverter 的 `MANAGED_CONFIG_PREFIX` 指向 Gateway 的 API URL。启动 entrypoint 会在可写的 `/base` named volume 中保留上游相对路径，并生成 `/base/subweb_default.ini` 作为 `default_external_config`。

该文件只包含镜像内的本地规则基（`clash_rule_base=base/forcerule.yml`）和关闭规则生成器的开关，不含远程 URL，也不使用镜像自带的示例配置：SubConverter v1.11.12 无法导入镜像内示例配置中的 `!!import:snippets/...`，而 `default_external_config` 留空会回落到程序内置的远程 Custom_OpenClash_Rules 地址。用户显式选择的 `config=` 仍然按请求传入，并继续经过 Gateway 的 egress 策略。`snippets/` 等相对资源必须与偏好文件位于同一 `/base` 树中。

## 客户端目标格式

前端只暴露锁定后端实际接受、且对混合协议订阅不会必然报错的 target：

| target | 客户端 | 输出 |
|---|---|---|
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

Surge 必须保留 `target=surge&ver=6` 的两个参数，不能把整个值编码成 `surge%26ver%3D6`。入口脚本禁用 `surge_policy_path` 和 `surfboard_policy_path`，由后端解析远程源并内联节点，避免将不兼容的源 URL 直接交给客户端。两者仍通过受管配置 URL 拉取转换结果。

## 权限

Compose 以 root 启动只执行一次 volume bootstrap，临时只授予 `CHOWN`、`SETUID`、`SETGID`，并使用只读 passwd/group 文件映射。entrypoint 完成目录初始化后切换到 UID/GID `101:101`，再启动上游进程。最终 PID 1 的 `CapEff` 必须为全零；不要授予 `NET_ADMIN`、`SYS_ADMIN` 或完整 capabilities。

运行时 root filesystem 只读，`/run/subconverter` 使用受限 tmpfs，日志经 supervisor 和 awk filter 处理。日志不得包含原始订阅 URL、Query、Token、IP 或完整短码。

## 健康检查

```sh
docker compose ps subconverter
```

健康检查请求容器内的 `/healthz`。若失败，先检查 `/base` volume 是否为新 volume、entrypoint 是否可执行、独立 Compose 服务是否以非 root UID 运行、`CapEff` 是否为零，以及 Gateway egress proxy 是否可达。不要通过给 SubConverter 发布端口或取消内部网络来绕过故障。

## 镜像升级

Docker 只在命名卷为空时把镜像自带的 `/base` 复制进卷。安装和升级流程按 Compose 项目名与镜像 digest 选择运行卷；新镜像不会继续沿用另一版本的 `pref.example.toml`、`profiles/` 和 `snippets/`。`./scripts/subweb.sh upgrade` 会比对镜像与运行卷中的 `pref.example.toml`，校验通过才保存环境配置；也可以单独运行 `npm run verify:subconverter-runtime`。旧卷不会自动删除，有自定义文件时先确认实际挂载并备份，再另行迁移；不要删除短链使用的 `redis-data` 卷。

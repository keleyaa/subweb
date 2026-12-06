# Subconverter Web

**自托管订阅转换与可选短链发行服务**

把订阅链接或节点转成客户端可拉取的订阅。选择客户端，生成并复制链接，再到客户端导入。「检查订阅」按需识别输出形态、查看每个来源的状态，并提示 DNS、ECH、规则是否有证据表明保留。

[快速部署](#快速部署) · [转换与兼容性](#转换与兼容性) · [文档导航](#文档导航)

<p align="center">
  <img src="./assets/readme/command-interface.png" alt="Subconverter Web 的固定黑色单句界面：粘贴订阅、选择 Mihomo 格式，再生成并复制链接" width="100%">
</p>

## 快速部署

准备 Docker Engine、Compose v2、Buildx、Node.js 24+、GitHub CLI（`gh`）、两个不同域名和外层 HTTPS 代理。启用短链时，再准备独立的 SHORT 域名和 Cloudflare Turnstile 配置。

```sh
git clone https://github.com/keleyaa/subweb.git
cd subweb
./scripts/subweb.sh install
```

| 模式 | 服务 | 域名 |
| --- | --- | --- |
| 仅转换 | Gateway、SubConverter | APP、API |
| 启用短链 | Gateway、SubConverter、Linkvirel、Redis | APP、API、SHORT |

只需要转换时，选择 `SHORT_LINKS_ENABLED=false`。安装向导要求显式选择 Gateway 版本；生产部署使用不可变镜像 digest，外部镜像沿用 [版本锁](deploy/versions.lock.json)。只有 Gateway 绑定宿主机回环端口；外层代理负责 TLS、访问控制与 Host 转发。

继续阅读 [Docker 部署](docs/deployment-docker.md)、[本机源码开发](docs/deployment-local.md) 或 [Linux VPS 部署](docs/deployment-vps.md)。

## 转换与兼容性

- **Mihomo、Sing-box、Surge 6、Shadowrocket**：已通过真实 Gateway 和锁定后端的合成样例拉取测试。Mihomo 与指定版本的 Sing-box 另经原生配置检查；Surge 6 和 Shadowrocket 的 App 导入与刷新仍待真机验收。
- **默认分流**：完整配置按客户端生成规则和策略组，节点订阅只包含节点。默认策略采用随仓库发布的本地规则，不等同于持续更新的完整远程规则集。见[默认分流范围与验收](docs/default-routing-delivery.md)。
- **原配置保留**：模板重新生成可能丢失私有 DNS、ECH 或分流规则。服务商已提供同客户端的原生订阅且不需改规则时，优先直接导入原链接。Shadowrocket 目标输出节点订阅，不是完整配置。
- **订阅隐私**：复制不触发请求；后端在转换或主动检查时才处理输入。普通转换不写数据库；主动创建的短链按 TTL 存入 Redis，持有短码即可访问，高敏感订阅不宜创建短链。

见 [客户端实测范围](docs/validation/interface.md)、[可选托管订阅](docs/deployment-docker.md#7-可选托管订阅链接) 和 [安全边界](docs/security.md)。

## 文档导航

| 我想了解 | 从这里开始 |
| --- | --- |
| 部署、域名和配置 | [部署总览](docs/deployment.md) · [配置](docs/configuration.md) |
| 转换链路与网络隔离 | [架构](docs/architecture.md) · [安全边界](docs/security.md) |
| 短链备份、恢复与升级 | [运维](docs/operations.md) · [维护与发布](docs/maintenance.md) |
| 验证改动 | `npm run verify:ci` · [Docker 集成验证](docs/validation/docker-integration.md) |

[完整文档索引](docs/README.md)

## Fork 与来源说明

本项目是 [stilleshan/subweb](https://github.com/stilleshan/subweb) 的独立维护版本，以 Go Gateway、受控请求策略和可复现部署为运行边界。订阅转换由 [Aethersailor/SubConverter-Extended](https://github.com/Aethersailor/SubConverter-Extended) 执行。详见 [第三方来源](docs/third-party-sources.md) 和 [许可证](LICENSE)。

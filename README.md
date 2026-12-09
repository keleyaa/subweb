<div align="center">

# Subconverter Web

**自托管订阅转换与可选短链发行服务**

[![License: GPL-3.0](https://img.shields.io/badge/License-GPL--3.0-222632?style=flat-square&labelColor=13151b)](LICENSE)
[![Go Gateway](https://img.shields.io/badge/Gateway-Go%201.27-7cc7ff?style=flat-square&labelColor=13151b)](services/gateway)
[![Frontend](https://img.shields.io/badge/UI-Vue%203%20%2B%20Vite-6ee7b7?style=flat-square&labelColor=13151b)](src)
[![Deploy](https://img.shields.io/badge/Deploy-Docker%20Compose%20%2B%20subwebctl-f3c969?style=flat-square&labelColor=13151b)](docs/deployment.md)

把订阅链接或分享节点转换为客户端可直接拉取的配置。支持按需「检查订阅」识别输出形态、各来源状态及 DNS / ECH / 规则保留证据。

[核心特性](#核心特性) · [快速部署](#快速部署) · [架构与安全边界](#架构与安全边界) · [转换与兼容性](#转换与兼容性) · [文档导航](#文档导航)

</div>

<p align="center">
  <img src="./assets/readme/command-interface.png" alt="Subconverter Web 的 Graphite Studio 深色单工作台界面：粘贴订阅、选择 Mihomo 等客户端格式，生成并复制脱敏预览链接" width="100%">
</p>

---

## 核心特性

| 能力 | 说明 |
| --- | --- |
| **Graphite Studio 深色工作台** | 居中单卡片聚焦转换主链路；常用 6 种客户端一键直选，其余格式按需展开；输出托盘默认脱敏遮蔽订阅与 Token，复制始终取原始链接。 |
| **零工具链部署（`subwebctl`）** | 生产宿主机只需 **Docker Engine + Compose v2**，无需 Node.js、`gh` CLI 或克隆整套源码；单文件静态 Go CLI 负责初始化、启停、自检、RDB 备份恢复与原子回滚升级。 |
| **自包含只读容器与纵深隔离** | Gateway、自包含 SubConverter（`101:101`）与 Linkvirel 全程非 root + 只读根文件系统 + `cap_drop: ALL`；SubConverter 无法直连公网，所有外部拉取必须经由 Gateway 受控 egress 代理。 |
| **分层编排、按需启用** | 基础层仅运行 2 个容器完成转换；按需叠加短链层（Linkvirel + Redis + Turnstile）或管理员托管订阅层（可轮换、可撤销），互不耦合。 |

---

## 快速部署

### 方式一：生产部署（推荐，零宿主机工具链）

准备 **Docker Engine 27+、Compose v2**、两个不同域名（APP、API）以及外层 HTTPS 反向代理；启用短链时再准备独立的 SHORT 域名和 Cloudflare Turnstile 配置。

从 [GitHub Releases](https://github.com/keleyaa/subweb/releases) 下载对应架构的部署包（内含固化不可变镜像 digest 的 `deploy/images.env`、分层 Compose 文件与静态 `subwebctl`）：

```sh
mkdir -p /opt/subweb
tar -xzf subweb-vX.Y.Z-linux-amd64.tar.gz -C /opt/subweb
cd /opt/subweb

./subwebctl init   # 交互式向导（或传参自动化），生成 0600 权限 .env
./subwebctl up     # 拉取锁定镜像并启动健康栈
```

### 方式二：源码仓库与本地开发

```sh
git clone https://github.com/keleyaa/subweb.git
cd subweb

npm run dev            # 启动本地 Compose 依赖与 Vite 热更新开发服务
npm run build:subwebctl # 从源码编译静态 subwebctl 二进制
```

### 部署模式矩阵

| 模式 | Compose 组合（`COMPOSE_FILE`） | 运行服务 | 所需域名 |
| --- | --- | --- | --- |
| **仅转换**（`SHORT_LINKS_ENABLED=false`） | `compose.yaml` | Gateway、SubConverter | APP、API |
| **启用短链**（`SHORT_LINKS_ENABLED=true`） | `compose.yaml` + `compose.shortlinks.yaml` | Gateway、SubConverter、Linkvirel、Redis | APP、API、SHORT |
| **可选托管订阅**（`--managed-subscriptions`） | 以上任一 + `compose.managed.yaml` | 同上（追加 SQLite 卷） | 同上 |

> **关键生产契约：** 生产部署使用不可变镜像 digest，外部依赖版本沿用 [版本锁](deploy/versions.lock.json)。**只有 Gateway 绑定宿主机回环端口**（`127.0.0.1:18080`），外层代理负责 TLS 终止、访问控制与原始 `Host` 转发。

继续阅读：[Docker 部署](docs/deployment-docker.md) · [Linux VPS 与 systemd](docs/deployment-vps.md) · [本机源码开发](docs/deployment-local.md)

---

## 架构与安全边界

```mermaid
flowchart LR
  Proxy["外层 HTTPS 反向代理<br/>TLS / 认证 / Host 保留"] -->|"127.0.0.1:18080"| GW["Go Gateway<br/>路由 · SSRF/限流 · Egress"]
  GW -->|"internal: subconverter-egress"| SC["SubConverter<br/>非 root 101:101 · 只读"]
  SC -.->|":25502 受控 CONNECT :443"| GW
  GW -->|"internal: shortlink (可选)"| LV["Linkvirel<br/>非 root 65532"]
  LV -->|"internal: shortlink-redis"| RD[("Redis<br/>redis-data")]
```

- **受控请求策略**：`/sub` 强制校验 HTTPS、单次 DNS 解析拦截私网与 Rebinding、严格限制请求/响应体积、超时、并发槽位与 IP 限流；SubConverter 处于无公网的内部隔离网络。
- **订阅隐私边界**：复制转换链接纯本地完成、不触发网络请求；普通转换与主动体检均不落盘、不写数据库；Gateway 与 SubConverter 日志脱敏，不记录完整订阅 URL、Token、原始 IP 或完整短码。
- **短链安全边界**：主动创建的短链按 TTL 存入 Redis，持有短码即可访问，且创建流程经受限 `:25503` egress 强制验证 Cloudflare Turnstile（fail closed）；高敏感订阅不宜创建短链。

---

## 转换与兼容性

- **客户端覆盖（Mihomo、Sing-box、Surge 6、Shadowrocket 等）**：已通过真实 Gateway 与锁定后端的合成样例拉取与复拉测试。Mihomo 与指定版本的 Sing-box 另经原生配置校验；Surge 6 和 Shadowrocket 的 App 真机导入与刷新仍待真机验收。
- **内置默认分流**：完整配置使用固化在自包含 SubConverter 镜像中的本地规则与分客户端模板，转换时不依赖第三方在线规则服务；节点订阅仅输出节点列表。详见 [SubConverter 容器契约](deploy/subconverter/README.md)。
- **原配置保留**：模板重新生成可能丢失源订阅的私有 DNS、ECH 或自定义规则。若服务商已提供同客户端原生订阅且无需改规则，请优先使用「原样直拉」导入原链接。

详见：[浏览器与客户端验收](docs/validation/interface.md) · [可选托管订阅](docs/deployment-docker.md#7-可选托管订阅链接) · [安全边界](docs/security.md)

---

## 文档导航

| 我想了解 | 推荐入口 |
| --- | --- |
| 部署流程、域名划分与环境变量 | [部署总览](docs/deployment.md) · [Docker 部署](docs/deployment-docker.md) · [配置参考](docs/configuration.md) |
| 外层反代、VPS 托管与定时备份 | [外层 Nginx 示例](docs/deployment-nginx.md) · [Linux VPS 与 systemd](docs/deployment-vps.md) |
| 转换链路、网络隔离与安全策略 | [架构说明](docs/architecture.md) · [安全边界](docs/security.md) · [SubConverter 契约](deploy/subconverter/README.md) |
| 备份恢复、原子升级与版本发布 | [运维手册](docs/operations.md) · [维护与发布](docs/maintenance.md) |
| 本地开发与验证门禁 | `npm run verify:ci` · [Docker 集成验证](docs/validation/docker-integration.md) |

查看全部文档：[完整文档索引](docs/README.md)

---

## Fork 与来源说明

本项目是 [stilleshan/subweb](https://github.com/stilleshan/subweb) 的独立维护版本，以 Go Gateway、受控请求策略、自包含只读容器和可复现部署为运行边界。订阅转换由 [Aethersailor/SubConverter-Extended](https://github.com/Aethersailor/SubConverter-Extended) 执行。详见 [第三方来源](docs/third-party-sources.md) 与 [GPL-3.0 许可证](LICENSE)。

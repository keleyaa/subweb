<h1 align="center">
  <img src="./assets/readme/hero.svg" width="100%" alt="Subweb Converter · 自托管订阅转换工作台">
</h1>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#转换示例">转换示例</a> ·
  <a href="#支持的目标">支持的目标</a> ·
  <a href="docs/deployment.md">部署</a> ·
  <a href="docs/README.md">完整文档</a>
</p>

把多个订阅或节点链接转换成客户端能读的配置。选好目标后，先用 **X 光诊断** 看哪些节点被过滤、哪些 DNS 或 ECH 设置发生了变化，再将链接导入客户端。

**Subweb Converter v1.0.1** 将 Vue 工作台和 Go 转换引擎打包为一个可执行文件。只做转换时无需数据库。短链和托管订阅使用内置的 bbolt 存储。

## 快速开始

### 从源码启动工作台

需要 Go 1.27.5、Node.js 24 或更新版本、npm 11 或更新版本。已下载 Linux 发行包可直接[部署到服务器](#部署到服务器)。

在源码根目录打开两个终端。下面的示例只监听本机回环地址，不创建数据库。

**终端一** 安装依赖、构建页面，再编译并启动服务。

```bash
npm ci
npm run build
CGO_ENABLED=0 go build -trimpath \
  -o subweb ./cmd/subweb
APP_DOMAIN=studio.example.test \
  API_DOMAIN=api.example.test \
  API_URL=http://localhost:5173 \
  LISTEN_ADDR=127.0.0.1:18080 \
  SHORT_LINKS_ENABLED=false \
  MANAGED_SUBSCRIPTIONS_ENABLED=false \
  ./subweb serve
```

**终端二** 启动 Vite。它负责把页面配置和转换请求转发到相应域名，省去修改本机 hosts 的步骤。

```bash
APP_DOMAIN=studio.example.test \
  API_DOMAIN=api.example.test \
  SUBWEB_PORT=18080 \
  npm run dev -- --strictPort
```

打开 [localhost:5173](http://localhost:5173/)，粘贴下方示例，选择 **sing-box**，生成链接后点击 **X 光诊断**。不要把 Vite 暴露到局域网或公网。用完后分别按 Ctrl+C 停止两个进程。

### 部署到服务器

从 [GitHub Releases](https://github.com/keleyaa/subweb/releases) 下载与服务器架构匹配的 Linux 发行包，按[安装与迁移指南](docs/deployment.md#1-全新单容器部署)校验并解压。首次部署需要两个不同的域名、HTTPS 反代和固定摘要的镜像。启用短链时再准备第三个域名。

只有源码时，可先用上方命令或[开发容器](docs/deployment.md#开发容器)验证。源码目录不含发行包生成的 `deploy/images.env`，示例文件中的全零摘要不能用于部署。

## 转换示例

这是一个合成的 Shadowsocks 节点，只用来验证格式。转换过程不连接该节点。

```text
ss://YWVzLTEyOC1nY206ZXhhbXBsZQ@node.example.test:443#demo
```

也可以只启动终端一，直接请求内置后端。保留 `Host` 请求头，服务会据此选择转换接口。

```bash
curl -fsSG --noproxy '*' \
  http://127.0.0.1:18080/sub \
  -H 'Host: api.example.test' \
  --data-urlencode 'url=ss://YWVzLTEyOC1nY206ZXhhbXBsZQ@node.example.test:443#demo' \
  --data 'target=singbox' \
  --data 'list=true' --data 'inspect=1'
```

诊断结果应包含 `inputNodes: 1`、`outputNodes: 1` 和 `protocolCounts.ss: 1`。移除最后的 `--data 'inspect=1'` 即可获取节点列表。

| 目标参数 | 在结果中查找 |
| --- | --- |
| `target=singbox` | JSON 的 `outbounds[0].type` 为 `shadowsocks` |
| `target=clash` | YAML 的 `proxies[0].type` 为 `ss` |

## 支持的目标

工作台提供 **14 种输出选项**。一次最多提交 10 个来源，可混合 HTTPS 订阅和节点 URI。输入可包含 Mihomo YAML、sing-box JSON、Surge 或 Loon INI、Base64 节点列表。

| 输出形式 | 目标 |
| --- | --- |
| YAML 或 JSON | Mihomo、Stash、sing-box、ClashR |
| 文本配置 | Surge 6、Surge 4、Loon、Quantumult X、Surfboard |
| 节点订阅 | Shadowrocket、v2rayN、v2rayNG、Quantumult、通用分享链接（Mixed） |

支持的协议族包括 Shadowsocks、ShadowsocksR、VMess、VLESS、Trojan、Hysteria、Hysteria2、TUIC、AnyTLS、WireGuard、SOCKS5、HTTP、Snell 和 Mieru。SOCKS4 与 SOCKS4a 仅可导出为 sing-box。具体组合以[节点兼容性](docs/configuration.md#节点兼容性)和目标客户端为准。

### 转换与部署兼容性

- **升级前检查** `TRUSTED_PROXY_CIDR`。若启用转发头，只填写实际反代的单地址（IPv4 `/32` 或 IPv6 `/128`）。旧的宽网段会导致启动失败，详见[升级与回退](docs/operations.md#升级与回退)。
- 需要**保留原有分流**时，使用完整配置，先检查 `preserve` 的诊断结果。它默认开启。需要拒绝近似转换时加 `strict=1`，DNS 无法等价保留会返回 422 `dns_incompatible`。
- **只取节点**时选择 `list=true`。分享链接不携带全局 DNS 或规则。显式填写远程 INI 后，分享链接目标也会下载并检查该配置。
- **订阅源限制服务器 IP** 时，可选 `mode=provider` 让客户端直拉 HTTPS 订阅。仅适用于 Mihomo、Stash、Surge 6 完整配置，Surge 6 只接受一个来源。

<details>
<summary>协议、规则与严格模式的常见差异</summary>

- AnyTLS 的空闲会话参数（`idle`）无法等价保留时会告警，严格模式返回 422。
- Hysteria2 带宽或跳端口间隔无法精确表示时会告警或过滤节点，严格模式返回 422。
- 文本目标无法表达拒绝策略时会提示，严格模式返回 422 `rule_incompatible`。
- 自定义 INI 的分组正则与节点筛选共享匹配时间预算，分组匹配超限会返回 400 `config_invalid`。
- Mihomo 源的部分协议在省略 `udp` 时默认关闭 UDP。跨客户端导出前检查[UDP 与包编码](docs/configuration.md#udp-与包编码)。
- 通过宿主机反代访问时，运行 `doctor` 和 `verify`，确认没有受信代理告警，避免不同用户共享同一限额。

</details>

## 数据去向

<p align="center">
  <img src="./assets/readme/pipeline.svg" width="100%" alt="浏览器生成链接，取用配置或诊断时请求后端，创建短链或托管订阅时写入站点数据库">
</p>

- **生成链接**在浏览器中完成。请求配置或诊断时，所选后端会收到订阅参数。使用自定义后端前，请确认你信任它。
- **普通转换**不把订阅写入站点数据库。链接和二维码可能包含完整凭据，避免将其放进公开截图、日志或问题报告。
- **短链与托管订阅**会保存目标或查询参数。托管快照还可保存转换结果。请限制数据库和备份的访问权限，定期进行[恢复演练](docs/operations.md#备份与恢复)。

## 文档索引

| 你想做什么 | 入口 |
| --- | --- |
| 选择阅读路径、查找复验记录 | [文档总览](docs/README.md) |
| 理解域名路由、出站请求与存储 | [架构](docs/architecture.md) |
| 设置环境变量、转换参数和 DNS | [配置参考](docs/configuration.md) |
| 部署容器、配置 Nginx 与 systemd、迁移 Redis | [部署指南](docs/deployment.md) |
| 检查健康、升级、回退、备份和排障 | [运维手册](docs/operations.md) |

当前审计修复覆盖节点与 DNS 聚合预算、订阅和规则集的 YAML 预检与解码一致性，以及维护命令取消和数据库属主恢复。发布前执行[源码资源回归](docs/deployment.md#源码资源回归)，部署前核对[资源限制](docs/operations.md#内存与磁盘用量)和[香港宿主机配置](docs/operations.md#香港线上宿主机配置同步)。

## 许可

项目采用 [GNU GPL v3](LICENSE)。Linux 发行包包含相同的许可文本。

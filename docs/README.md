# Subweb 文档

先按使用场景选入口。若在服务器上解压了 Linux 发行包，根目录的 `README.md` 和四份手册可以离线阅读。源码仓库另含开发环境、测试与复验记录。

## 先完成一次转换

| 任务 | 从这里开始 | 完成标志 |
| --- | --- | --- |
| 在本机试用 | [启动工作台](../README.md#快速开始) | 能打开页面并用示例节点执行诊断 |
| 直接调用接口 | [示例请求](../README.md#转换示例) · [参数表](configuration.md#sub-查询参数) | 输入和输出节点数均为 1 |
| 选择目标格式 | [输出选项](../README.md#支持的目标) · [兼容性](configuration.md#节点兼容性) | 了解哪些字段会被转换、过滤或拒绝 |
| 排查分流差异 | [出站链](configuration.md#出站链的保留范围) · [DNS 解析与分流](configuration.md#dns-解析与分流) | 能区分源配置、近似转换和默认回退 |

## 建站与维护

- [架构与数据流](architecture.md)说明域名分工、远程抓取、缓存、可选存储和故障边界。先确定是否需要持久化。
- [配置参考](configuration.md)列出环境变量、工作台配置、查询选项、[短链](configuration.md#短链)与[托管订阅](configuration.md#托管订阅)。直接运行、初始化和 Compose 的部分默认值不同。
- [部署指南](deployment.md)覆盖安装包校验、网桥引导、反向代理、systemd 和[旧版 Redis 迁移](deployment.md#迁移前检查)。在独立目录和端口上演练后再切换流量。
- [运维手册](operations.md)列出[日常检查](operations.md#日常检查)、[备份与恢复](operations.md#备份与恢复)、[升级与回退](operations.md#升级与回退)及[故障排查](operations.md#常见故障排查)。

## 开发与发布验证

从[开发容器](deployment.md#开发容器)或源码启动。发布前用同一份候选源码完成[构建与测试](deployment.md#构建与测试)、[长稳](deployment.md#3-从源码复验长稳)、[浏览器及 Redis](deployment.md#4-从源码复验浏览器与-redis-迁移)和[独立 Linux 验收](deployment.md#5-linux-systemd-验收边界)。离线自检只检查脚本和约束，无法替代真实环境。

### 内核复验

历史记录使用合成订阅。复验当前版本时重新导出配置，使用文中指定版本和编译选项。Mihomo 检查 Stash、ClashR 只能提供语法参照。不要把配置检查通过当作已连接代理或已覆盖全部客户端。

| 需要复验的范围 | 操作 |
| --- | --- |
| 早期样本 | [R41](verification/r41-kernels.md) 记录独立的 R35～R41 操作 |
| 全部样本 | 从 [R42](verification/r42-kernels.md) 的两段 Bash 开始，依次补跑 [R43](verification/r43-kernels.md)、[R44](verification/r44-kernels.md)、[R45](verification/r45-kernels.md)、[R46](verification/r46-kernels.md) 的新增样本 |
| 计数口径 | [R46 汇总](verification/r46-kernels.md#历史和本轮计数)共 2,777 份正向配置，另有 181 个探针。不要把已包含的 R41 再加一次 |

### 长稳与验收边界

[R51 审计修复验收](verification/r51-audit.md)记录四阶段 14 项修复、1 GiB 容器的 250 MiB 峰值门槛、无 Go 发行包验收及 R50 验证口径勘误。

[R49 审计修复验收](verification/r49-audit.md)记录 YAML 重复键校验、内联和远程来源的 HTTP 错误、规则集内存峰值，以及 R47、R48 资源回归和 300 秒长稳结果。

[R48 审计修复验收](verification/r48-audit.md)记录订阅 JSON 和 YAML 的结构预算、四路并发峰值、DNS 策略一致性与 300 秒长稳结果。升级前请核对[代理来源、Nginx 限制和 Turnstile 配置](operations.md#升级与回退)。

[R47 审计修复验收](verification/r47-audit.md)记录 DNS 和远程规则集的容器内存实测、Mihomo 策略语义、浏览器与部署门禁，以及升级前需核对的代理地址。

[引擎基线](verification/r39-soak.txt)和引擎、HTTP 联合记录（[R40](verification/r40-soak.txt) · [R41](verification/r41-soak.txt) · [R42](verification/r42-soak.txt) · [R43](verification/r43-soak.txt) · [R44](verification/r44-soak.txt) · [R45](verification/r45-soak.txt) · [R46](verification/r46-soak.txt)）保留当次镜像标识、负载和采样。历史提交号及本地镜像名只标识当时的环境，不保证可从当前仓库或镜像站获取。部分原始记录由回归测试按字节校验，请另存新结果。

发布复核需要检查当前候选版本的功能、打包和部署结果，并确认没有未解决的阻断或高优先级问题。历史验证未覆盖独立 Linux 主机上的 systemd 定时触发、写入权限和恢复闭环。缺少真机证据时，应明确记录未验证项和任何单独的书面豁免。

- [R52 修复与验收记录](verification/r52-audit.md)覆盖 16 项审计问题、容器资源峰值与离线发行包验证。

- [R53 修复与验收记录](verification/r53-audit.md)覆盖解析预算、渲染峰值、规则集缓存、运维信号与恢复属主。

- [R54 修复与验收记录](verification/r54-audit.md)覆盖 YAML 行首 BOM、模糊测试、确定性工作量断言与容器计时中位数。

- [R55 修复与验收记录](verification/r55-audit.md)覆盖连续流首 BOM、规则集预检与解码对齐、R50/R52 测试稳定性和 1 GiB 容器复验。

- [R56 修复与验收记录](verification/r56-audit.md)覆盖订阅 YAML 流首 BOM 规范化、Base64 入口回归、完整 4 MiB 容器验收及 R50/R51 独立计时门禁。

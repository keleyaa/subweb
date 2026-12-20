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

从[开发容器](deployment.md#开发容器)或源码启动。发布前用同一份候选源码完成[构建与测试](deployment.md#构建与测试)、[资源回归](deployment.md#源码资源回归)、[长稳](deployment.md#3-从源码复验长稳)、[浏览器及 Redis](deployment.md#4-从源码复验浏览器与-redis-迁移)和[独立 Linux 验收](deployment.md#5-linux-systemd-验收边界)。离线自检只检查脚本和约束，完整验收还需执行对应运行时流程。

### 内核复验

历史记录使用合成订阅。复验当前版本时重新导出配置，使用文中指定版本和编译选项。Mihomo 检查 Stash、ClashR 只能提供语法参照。不要把配置检查通过当作已连接代理或已覆盖全部客户端。

| 需要复验的范围 | 操作 |
| --- | --- |
| 早期样本 | [R41](verification/r41-kernels.md) 记录独立的 R35～R41 操作 |
| 全部样本 | 从 [R42](verification/r42-kernels.md) 的两段 Bash 开始，依次补跑 [R43](verification/r43-kernels.md)、[R44](verification/r44-kernels.md)、[R45](verification/r45-kernels.md)、[R46](verification/r46-kernels.md) 的新增样本 |
| 计数口径 | [R46 汇总](verification/r46-kernels.md#历史和本轮计数)共 2,777 份正向配置，另有 181 个探针。不要把已包含的 R41 再加一次 |

### 审计修复与历史验收

`verification/` 按轮次保留当次基线、命令、结果和未验证项。当前参数与操作步骤由配置、部署和运维手册维护。复验使用同一份候选源码，资源脚本的当前范围见[源码资源回归](deployment.md#源码资源回归)。

| 记录 | 主要范围 |
| --- | --- |
| [R56](verification/r56-audit.md) | 订阅 YAML 流首 BOM 规范化、Base64 入口、完整 4 MiB 容器验收、R50/R51 独立计时门禁 |
| [R55](verification/r55-audit.md) | 连续流首 BOM、规则集预检与解码对齐、R50/R52 确定性预算与计时中位数 |
| [R54](verification/r54-audit.md) | 中途行首 BOM、模糊测试、确定性工作量与容器计时 |
| [R53](verification/r53-audit.md) | 解析与渲染预算、规则集缓存、运维信号、恢复属主 |
| [R52](verification/r52-audit.md) | 节点聚合预算、托管读槽、取消传播、容器资源与离线发行包 |
| [R51](verification/r51-audit.md) | 四阶段修复、250 MiB 专项峰值门限、无 Go 发行包、R50 验证口径勘误 |
| [R50](verification/r50-audit.md) | 四阶段修复、1 GiB 容器、Nginx 缓冲和维护命令 |
| [R49](verification/r49-audit.md) | YAML 重复键、HTTP 错误、规则集内存和 300 秒长稳 |
| [R48](verification/r48-audit.md) | JSON/YAML 结构预算、四路并发、DNS 策略和 300 秒长稳 |
| [R47](verification/r47-audit.md) | DNS 与规则集资源、Mihomo 策略、浏览器和部署门禁 |

R54–R56 的 BOM 修复依次补齐预检、规则集和订阅解码入口。R55 的 R50 耗时中位数由 R52 脚本检查，R56 将同一门禁补入 R50/R51 独立脚本。

[引擎基线](verification/r39-soak.txt)和引擎、HTTP 联合记录（[R40](verification/r40-soak.txt) · [R41](verification/r41-soak.txt) · [R42](verification/r42-soak.txt) · [R43](verification/r43-soak.txt) · [R44](verification/r44-soak.txt) · [R45](verification/r45-soak.txt) · [R46](verification/r46-soak.txt)）保留当次镜像标识、负载和采样。历史提交号及本地镜像名对应当时环境。部分原始记录由回归测试按字节校验，新结果应另存。

发布复核需要检查当前候选版本的功能、打包和部署结果，并确认没有未解决的阻断或高优先级问题。独立 Linux 主机上的 systemd 定时触发、写入权限和恢复闭环，以及真实 rootless/userns 环境，仍需对应环境的验收证据。缺少证据时保留未验证项和任何单独的书面豁免。

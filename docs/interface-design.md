# 界面设计规范（Graphite Studio）

## 目标与结构

Subconverter Web 采用深色单工作台布局（Graphite Studio），围绕居中 `720 px` 卡片完成核心订阅转换闭环，无侧栏、无营销式 Hero、无明暗主题切换或第二套浅色样式。

- **顶栏与底栏**：顶部仅保留简洁品牌标识（`Subconverter Web`），底部提供最小化辅助信息，不分散主流程注意力。
- **核心工作台卡片**：
  1. **订阅输入区（`#subscription-urls`）**：直接粘贴一条或多条订阅链接 / 分享节点（支持换行分隔），不藏在二次弹窗里。
  2. **客户端格式选择**：直接展示 6 种常用客户端（Mihomo、Stash、Surge 6、Quantumult X、Loon、Sing-box），其余 8 种及兼容格式通过折叠开关按需展开；单选按钮组（`radiogroup`）配合各客户端专属指示色点。
  3. **参数触发卡片**：规则配置、转换后端、过滤与开关等高级参数以清晰紧凑的触发卡片呈现，按需展开编辑区，一次只展开一个；Esc 关闭并把焦点还给触发控件。
  4. **主操作栏**：提供「生成并复制」、「检查订阅」与可选的「生成短链」（仅在后端开启短链时显示）。生成与复制转换地址完全在浏览器本地完成，不触发网络请求；只有主动点击「检查订阅」才向默认转换后端发起体检请求。
  5. **结果托盘（`.output-tray`）**：实时展示生成的转换链接，默认对嵌入的订阅 URL、规则地址和 Token 进行脱敏遮蔽（含悬停与辅助文本），复制按钮始终复制原始完整链接；剪贴板被拒绝时展开手动复制框并全选。
- **辅助工具抽屉**：卡片下方按需提供「原样直拉导入」、「Mihomo 本地有限覆写」与「托管订阅管理」（仅后端启用时显示），统一使用深色表面令牌与焦点环。

## 表面令牌与字体

- **固定深色色板**：画布 `#0a0b0e`（`--bg`）、主卡片表面 `#13151b`（`--surface`）、抬升控件 `#181b23`（`--surface-elevated`）、内嵌输入框 `#0c0e12`（`--surface-inset`）、主正文 `#f3f4f6`（`--ink`）、次级正文 `#c8cdd8`（`--ink-2`）、弱辅助文本 `#7c8496`（`--ink-3`）、边界 `#222632`（`--rule`）与强边界 `#343a4a`（`--rule-strong`）、焦点与标记色 `#7cc7ff`（`--focus`）。
- **零远程字体与零冗余自托管大字体**：正文使用系统中文无衬线字体栈（`--sans`），链接、代码与技术参数使用系统等宽字体栈（`--mono`）。
- **克制的视觉边界**：不使用玻璃拟态 `backdrop-filter`、装饰渐变光球、营销式编号或 `transition: all`。

## 客户端与配色

每个客户端选项配有独立识别圆点色（`--opt-accent`）：

| 客户端 | `target` | 指示色 |
| --- | --- | --- |
| Mihomo / Clash | `clash` | `#d4f25a` |
| Stash | `stash` | `#7cc7ff` |
| Surge 6 | `surge&ver=6` | `#ff8a5c` |
| Quantumult X | `quanx` | `#ff9dc0` |
| Loon | `loon` | `#c9a7ff` |
| Sing-box | `singbox` | `#f0c063` |
| Surfboard | `surfboard` | `#6fe0d0` |
| Shadowrocket | `shadowrocket` | `#8fa8ff` |
| v2rayN | `v2rayn` | `#5fd3ae` |
| v2rayNG | `v2rayng` | `#9ae66e` |
| 通用分享链接 | `mixed` | `#cfcdc5` |

- 常用 6 种直接可见；其余格式及兼容格式（`clashr`、`quan`、`surge&ver=4`）在下方按需展开。
- 不暴露 `ss`、`ssr`、`v2ray`、`vless`、`trojan`、`hysteria2` 等单协议专用 target，避免混合订阅返回 `400`。
- 所有 target 原样拼入 `target=`；Surge 保留 `target=surge&ver=6` 两个参数，不做整体转义。

## 反馈与无障碍

- 悬停或键盘 Tab 聚焦带 `data-hint` 的交互元素时显示操作说明，Esc 可立即关闭；提示不读取用户输入、不发请求、不触发复制或展开。触屏设备直接点按操作。
- 输入变化后旧结果与旧短链立即失效，避免误复制过期链接。
- 短链成功创建后才展示短链与有效期；触发限流时按钮进入倒计时禁用态。
- 所有主要交互目标满足 `44 px` 触控高度；`prefers-contrast: more` 下加深边界；`prefers-reduced-motion: reduce` 下取消位移动画与过渡。

## 后端兼容边界

前端仅暴露锁定后端 `SubConverter-Extended v1.11.12` 实际接受、且对混合协议订阅不会必然报错的 target：

- Clash / Stash：可解析 YAML；
- Surge / Surfboard：含 `#!MANAGED-CONFIG` 的受管配置；
- Quantumult X：含 `[general]` 的配置；
- Loon：含 `[General]` 的配置；
- Sing-box：可解析 JSON；
- Shadowrocket / v2rayN / v2rayNG / mixed：可解码 Base64 分享链接。

验证记录见 [界面验证](validation/interface.md)。

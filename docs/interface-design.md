# 单句界面规范

## 目标与结构

界面是一块固定黑色的单任务书写面。用户进入页面后只看到一句中文：

> 把［订阅］转成［客户端］，规则用［远程配置］，其余［高级参数］。

- 顶部只保留紧凑品牌，不提供明暗主题切换、主题持久化或第二套浅色样式。
- 整个转换表单就是这一句话；没有独立卡片、侧栏、步骤条或多页面流程。
- 每个下划线词都是一个可编辑入口。点击后在这句话下方就地展开一个编辑区，不弹窗、不覆盖句子。
- 编辑区一次只展开一个；关闭后焦点回到触发它的词。
- 句子下方是落款：由哪个后端生成、完整链接、复制结果与短链。
- 生成和复制转换地址在浏览器本地完成。只有主动点「检查订阅」才请求默认转换后端；检查不是客户端导入验证。短链继续保留 Turnstile 与限流倒计时。

## 黑色表面与字体

- 页面只有一套固定黑色主题：背景 `#12110f`，表面 `#1c1a17`，正文 `#f1ede4`，次级文字 `#c9c3b6`，弱文字 `#9a9487`。
- 展示字使用自托管的得意黑（SIL OFL 1.1）；正文使用系统中文无衬线；链接与数字使用等宽字体。
- 实词用大号展示字，虚词用系统字，两者按同一基线连排，形成一句话而不是“表单字段”。
- 不使用渐变、玻璃材质、背景模糊、装饰光球、01/02/03 编号或英文大写宽字距小标签。
- 中文标点跟随前一个词，不单独换行。

## 客户端与配色

每个常用输出格式有自己的颜色。颜色同时出现在客户端选项前的圆点、句子里的客户端词和主按钮键帽上，因此“换客户端”是一次可见的整体换色。

| 客户端 | `target` | 颜色 |
|---|---|---|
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

- 常用 6 种直接显示：Mihomo、Stash、Surge 6、Quantumult X、Loon、Sing-box。
- 其余格式和兼容格式在下方展开：Surfboard、Shadowrocket、v2rayN、v2rayNG、通用分享链接，以及 ClashR、Quantumult、Surge 4。
- 不再提供 `ss`、`ssr`、`v2ray`、`vless`、`trojan`、`hysteria2` 这类协议专用 target：订阅里没有对应协议时后端会返回 `400`，与“转换出来必须能导入”冲突。
- 所有 target 直接拼进 `target=`，Surge 保留 `target=surge&ver=6` 的两个参数，不能再整体编码成 `surge%26ver%3D6`。

## 反馈与交互

- 鼠标停留在按钮、选项、链接或折叠标题时，显示该操作的说明；Tab 聚焦也可阅读，Esc 可收起。提示不读取输入、文件名、地址或令牌，不发请求、不复制、不展开面板。触屏直接点按，不需要先看提示。
- 主按钮是一颗有行程的键帽：`pointerdown` 下沉，`pointerup` 回弹，复制成功后停在按下位置；句号随客户端颜色变化。
- 键盘触发（Enter、Space、`⌘/Ctrl+Enter`、Esc）不播放位移动画，只切换状态。
- 链接在落款里实时预览；默认遮蔽嵌入的订阅地址、规则地址和 token（含悬停与辅助文本），复制始终是原始链接；剪贴板被拒绝时展开手动复制框并全选。
- 输入变化后旧结果立即失效，避免复制过期链接。
- 短链成功后才显示短链与有效期；限流时按钮进入倒计时禁用状态。
- 所有交互目标不小于 `44 px`；焦点环使用当前客户端颜色，同时在 `prefers-contrast: more` 下加深边界。
- `prefers-reduced-motion` 下移除位移、缩放和展开动画。

## 后端兼容边界

界面只暴露锁定后端 `SubConverter-Extended v1.11.12` 实际接受、且对混合协议订阅不会必然报错的 target。`clash`、`stash`、`surge&ver=6`、`quanx`、`loon`、`singbox`、`surfboard`、`shadowrocket`、`v2rayn`、`v2rayng`、`mixed` 已用同一份 SS + VMess 订阅逐一请求并检查输出：

- Clash / Stash 输出可解析的 YAML；
- Surge / Surfboard 输出带 `#!MANAGED-CONFIG` 的配置；
- Quantumult X 输出带 `[general]` 的配置；
- Loon 输出带 `[General]` 的配置；
- Sing-box 输出可解析的 JSON；
- Shadowrocket / v2rayN / v2rayNG / mixed 输出可解码的 Base64 分享链接。

验证记录见 [界面验证](validation/interface.md)。

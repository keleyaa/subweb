# 单句界面验证

当前界面验证覆盖固定黑色单句界面，不验证用户可见的浅/深主题切换。

## 浏览器覆盖

真实 Chromium 测试覆盖桌面 `1440 × 900` 与移动 `390 × 844`，并覆盖以下行为：

- 固定黑色单句界面、句子内联、落款和主键帽，无横向溢出；
- 最新客户端格式（Mihomo、Stash、Surge 6、Quantumult X、Loon、Sing-box、Surfboard、Shadowrocket、v2rayN、v2rayNG、通用分享链接）以及兼容格式；
- 切换客户端后 `target` 值、句子里的客户端词和键帽颜色同步变化；
- 订阅输入、远程配置、订阅后端、生成与自动复制；
- 剪贴板拒绝后的手动复制反馈；
- 同源 `/short-api/links` 短链 POST、Turnstile challenge/retry 与输入变化后的旧结果失效；
- 编辑区一次只展开一个、`aria-expanded`、Esc 关闭和焦点归还；
- 高级参数的草稿、保存、重置与状态摘要；
- `44 px` 交互目标、键盘焦点、减少动效与增强对比度；
- 禁用渐变、透明滤镜和 `transition: all`。

运行：

```sh
npm run test:e2e
```

## 后端格式验证

在本地启动锁定后端，用一份同时包含 Shadowsocks 与 VMess 节点的订阅逐一请求：

```sh
for target in clash stash 'surge&ver=6' quanx loon singbox surfboard shadowrocket v2rayn v2rayng mixed; do
  curl -sS --max-time 60 -o "/tmp/target-$target.out" \
    "http://127.0.0.1:25500/sub?target=$target&url=<encoded-subscription>"
done
```

检查项：

- Clash / Stash：YAML 可解析；
- Surge 6 / Surfboard：首行是 `#!MANAGED-CONFIG`；
- Quantumult X：含 `[general]`；
- Loon：含 `[General]`；
- Sing-box：JSON 可解析；
- Shadowrocket / v2rayN / v2rayNG / mixed：Base64 可解码。

## 人工检查

发布前应在不含真实订阅值的页面上检查：

1. 宽屏下句子是否仍然读成「把订阅转成客户端，规则用配置，其余按默认」；
2. 切换 Mihomo、Stash、Surge 6、Sing-box 时，客户端词和主键帽是否换成对应颜色；
3. 点任意下划线词，编辑区是否在该句下方就地展开，而不是弹窗或跳到页面底部；
4. 移动端是否保持单列、无横向滚动，长链接是否完整可读；
5. 结果、短链、保存、重置和复制按钮是否都有一致的 hover、按下、焦点与禁用反馈；
6. 页面是否没有主题切换控件、玻璃材质、渐变、装饰光球或营销式 Hero。

README 使用一张不含真实订阅值、Token、短码或运行时数据的固定黑色单句界面截图作为产品预览。

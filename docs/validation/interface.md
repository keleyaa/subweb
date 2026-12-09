# 界面与客户端验证

当前界面验证覆盖 Graphite Studio 深色单工作台界面，不验证明暗主题切换。

## 浏览器覆盖

真实 Chromium（Playwright）测试覆盖桌面 `1440 × 900` 与移动 `390 × 844`，验证以下行为：

- Graphite Studio 深色单卡片工作台、直接订阅输入区、客户端单选胶囊与输出托盘，无横向溢出；
- 客户端格式选项（常用 6 种直接可见 + 其余 8 种与兼容格式按需展开）；
- 切换客户端后 `target` 参数、选中态与客户端指示色同步更新；
- 订阅输入、远程规则、转换后端、生成与自动复制；
- 剪贴板拒绝后的手动复制反馈；
- 复制不触发网络请求；主动检查对超时、限流和地址策略拒绝给出明确建议，对未知错误使用通用提示而不回显上游原文；自定义后端不参与检查；
- 同源 `/short-api/links` 短链 POST、Turnstile challenge/retry 与输入变化后旧结果失效；
- 鼠标和 Tab 动作提示仅展示静态说明，不发请求或复制；触屏单次点按操作；提示可见时 Esc 不丢失高级参数草稿；
- 参数编辑抽屉一次只展开一个、`aria-expanded`、Esc 关闭和焦点归还；
- 高级参数草稿、保存、重置与状态摘要；
- `44 px` 交互目标、键盘焦点、减少动效（`prefers-reduced-motion`）与增强对比度（`prefers-contrast`）；
- 禁用玻璃模糊滤镜、渐变装饰和 `transition: all`。

首次准备安装 Playwright 锁定的 Chromium，再运行：

```sh
npx playwright install chromium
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

## Gateway 与客户端验证

`npm run verify:integration` 通过真实 Gateway 和锁定后端各请求 Mihomo、Stash、Surge 6、Sing-box、Shadowrocket、Surfboard 两次，检查输出节点、跟随返回的 Surge 6（保留 `ver=6`）和 Surfboard 受管 URL，并验证直接粘贴 Hysteria 2 节点。Mihomo 和 Stash 的测试同时检查没有旧字段及样例节点，策略组成员与规则目的地均可解析，且规则不只有兜底。重复请求验证 HTTP 拉取链路，不等同于客户端自动刷新。

| 客户端 | 当前实测范围 |
| --- | --- |
| Mihomo | `v1.19.32` 原生 `-t` 校验通过，包括 Hysteria 2 样例。 |
| Sing-box | 官方 `1.14.7` 与 `1.15.0-alpha.16` 的 `sing-box check` 通过；此项是配置解析检查，不是 TUN 实际运行验证。 |
| Surge 6 | 通过 Gateway 得到含预期节点与受管刷新 URL 的配置；另用隔离远程样例确认不再直接使用源订阅的 `policy-path`。尚未在 Surge 6 应用实际导入与刷新。 |
| Shadowrocket | 节点订阅解码后包含预期节点；不是完整配置，尚未在应用实际导入与刷新。 |

### Surge 6 与 Shadowrocket 的真机验收

使用设备可以访问的**隔离 HTTPS 测试部署**，不要使用生产入口或真实订阅。不切换日常使用的配置、不启动代理；假节点只用于验证导入和刷新，不能用来验证代理连通性。

1. 在测试网页粘贴 `ss://YWVzLTEyOC1nY206c3ludGhldGlj@192.0.2.10:8388#fixture-node`。分别选择 Surge 6 和 Shadowrocket，生成两条转换链接。
2. **Surge 6**：以 `subweb-fixture` 为名从 URL 导入测试远程配置。确认能预览配置且含 `fixture-node`；用 App 的配置更新操作刷新，再次确认解析无错误且该节点仍在。
3. **Shadowrocket**：以 `subweb-fixture` 为名添加订阅 URL，而不是作为单节点添加。确认订阅组含 `fixture-node`；对测试订阅手动更新，再确认无解析错误且该节点仍在。
4. 对照测试 Gateway 的访问日志：每款 App 导入和刷新的时间范围内各有一次新的 `GET /sub`、状态 `200`（可记录两个不同的 `request_id`，不要记录完整 URL）。记录 App 版本、平台、首次导入结果和刷新结果。仅重复看到缓存的节点、或仅用 curl 拉取，不算真机通过。

### 原配置保留边界

用[合成 Mihomo 配置](../../tests/fixtures/subscription-preservation.yaml)在无公网网络的容器内通过 loopback 提供订阅，运行锁定的 `SubConverter-Extended v1.11.12`。`clash&list=true` 提取节点时保留了样例 VLESS 节点的 ECH 查询名；Sing-box 和 Shadowrocket 的输出保留了该节点但未保留其 ECH 参数；Surge 6 的样例输出包含 Shadowsocks 节点、未包含该 VLESS 节点。四种输出均未保留样例的源 DNS 策略。此测试只检查配置字段，不测试 ECH 握手或私有 DNS 实际连通性。

默认 Mihomo 完整配置可能引用源 URL 作为节点来源，该 URL 仍须支持 Mihomo。需要原始 DNS、ECH 和规则且无需修改配置时，直接把服务商提供的同格式原订阅导入客户端，不重新生成。

## 人工检查

发布前应在不含真实订阅值的页面上检查：

1. 宽屏下居中 `720 px` Graphite Studio 卡片、订阅输入区、客户端选项与操作栏排布清晰，无多余装饰；
2. 切换 Mihomo、Stash、Surge 6、Sing-box 等客户端时，选中态与生成链接中的 `target` 同步更新；
3. 点击规则配置或高级参数卡片，编辑区在卡片内就地展开，Esc 关闭后焦点回到对应触发卡片；
4. 移动端保持单列、无横向滚动，结果托盘脱敏显示且长链接不溢出；
5. 结果、短链、保存、重置和复制按钮均有一致的 hover、按下、焦点与禁用反馈；
6. 页面没有主题切换控件、玻璃模糊材质、装饰渐变光球或营销式 Hero。

README 使用一张不含真实订阅值、Token、短码或运行时数据的 Graphite Studio 界面截图作为产品预览。

## 订阅体检和托管订阅验收

- 体检最多检查 4 个来源，输出只允许格式、计数、状态和单源到期时间等摘要。复制链接本身不检查；显式检查会单独读取原源和转换结果，不跟随源端重定向或展开 Provider。上游按请求身份返回不同内容时，与客户端实际获得的配置可能不同。
- 源/结果未知时，字段显示「无法判断」。节点数量指已解析的内联节点；无法把合并、去重和过滤后的结果可靠归属到多个来源时，不显示来源贡献数。对照标记是静态证据，不证明配置可运行或节点连通。
- 原样导入不会更改链接。Mihomo 有限覆写仅接受可解析的单个内联配置；不跟随或改写外部 Provider。它只可在最前面增加一条精确域名直连规则，或仅合并名称和完整配置相同的内联节点。预览确认的是当时读取到的配置，后续客户端拉取时源内容仍可能变化。
- 在现有隔离 `npm run verify:integration` 上，可以同时提供 `MIHOMO_BIN`、`SING_BOX_STABLE_BIN`、`SING_BOX_PREVIEW_BIN` 三个绝对路径，分别固定为 `v1.19.32`、`1.14.7`、`1.15.0-alpha.16`。矩阵检查首次和再次拉取的真实输出，预发行版本结果不属于稳定支持声明。Surge 6 和 Shadowrocket 仍按本页真机步骤单独验收。
- 在同一隔离验证命令设置 `SUBWEB_VERIFY_MANAGED=1`，额外检查托管发布、刷新、重启持久性、旧地址轮换失效与撤销。仅用脚本生成的测试令牌，勿传入真实订阅。`go test ./internal/managedlinks` 覆盖权限拒绝、过去到期时间、缓存默认关闭，以及允许时的快照回退。

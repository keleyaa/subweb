# 配置与转换参考

按任务查阅 [部署变量](#运行时环境变量) · [限流与并发](#限流与并发) · [前端配置](#前端运行期配置) · [转换参数](#sub-查询参数) · [节点兼容性](#节点兼容性) · [出站链](#出站链的保留范围) · [DNS](#dns-解析与分流) · [分流规则](#分流规则) · [短链](#短链) · [托管订阅](#托管订阅)。

## 运行时环境变量

先区分三种配置入口。不要把 `.env`、订阅原文或管理令牌放进网页静态资源。

| 运行方式 | 配置来源 | 注意事项 |
| --- | --- | --- |
| 直接执行 `subweb serve` | 进程环境变量 | 不自动读取当前目录的 `.env`。默认开启短链，纯转换需显式关闭 |
| 使用 `subweb init` 和 `up` | 安装目录的 `.env` 与 `compose.yaml` | `init` 生成或重写配置。修改后需重建容器，详见[更新现有配置](operations.md#更新现有配置) |
| 开发容器 | `compose.dev.yaml` 和传入的开发环境 | 自行构建 `subweb:dev`，用独立项目名和端口避免与已有服务冲突 |

`.env.example` 用于说明格式。它启用了短链、关闭了 Turnstile，并含全零占位值。下表默认值按程序或模板分别说明，不应将示例文件原样投入运行。

### 镜像、资源和监听

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `COMPOSE_PROJECT_NAME` | `subweb` | `init` 在未指定时写入。影响容器、网络和卷的归属，多实例须使用不同项目名 |
| `COMPOSE_FILE` | `compose.yaml` | `init` 写入的部署模板名。运行开发容器时请显式指定 `-f compose.dev.yaml` |
| `SUBWEB_MEM_LIMIT` | `1g` | 两份 Compose 模板的容器内存上限，独立进程不读取 |
| `SUBWEB_CPUS` | `1` | 两份 Compose 模板的 CPU 上限，独立进程不读取 |
| `SUBWEB_IMAGE` | 必填 | 不可变镜像摘要 `ghcr.io/keleyaa/subweb@sha256:...` |
| `SUBWEB_PORT` | `18080` | 宿主机回环映射端口（`127.0.0.1:${SUBWEB_PORT}`），范围 1–65535。应用进程的实际监听地址由 `LISTEN_ADDR` 决定 |
| `SUBWEB_ALLOW_EMPTY_DB` | `false` | 仅用于有意预置的零字节文件，初始化会记录警告。Compose 常驻服务固定为 `false`，忽略宿主环境与 `.env` 的同名值。疑似截断时应从备份恢复。确认是预置空文件后，先停止访问同一数据卷的服务，再在一次性 `docker compose run -e SUBWEB_ALLOW_EMPTY_DB=1` 命令中显式覆盖 |
| `LISTEN_ADDR` | `0.0.0.0:8080` | 应用进程的监听地址，格式为 `主机:端口`，端口范围 1–65535。Compose 固定使用容器内的 8080 端口 |
| `DATA_DIR` | `/data` | 本地数据库和应用运行文件的目录。使用 Compose 时持久卷挂载到 `/data` |
| `LOG_LEVEL` | `info` | 应用日志级别，支持 `debug`、`info`、`warn`、`error` |

### 站点地址和代理

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `APP_DOMAIN` | 必填 | 前端工作台与管理接口域名（ASCII 合法域名） |
| `APP_ORIGIN` | `https://${APP_DOMAIN}` | 前端页面和写操作的 HTTPS 源，用于 canonical、Open Graph、Twitter 图片、JSON-LD、sitemap 和 robots。支持为非标准端口显式配置 `https://域名:端口`。主机须与 `APP_DOMAIN` 一致，不接受路径、账号、查询或片段 |
| `API_DOMAIN` | 必填 | `/sub` 与 `/managed/*` 转换域名（须与 `APP_DOMAIN` 不同） |
| `API_URL` | `https://${API_DOMAIN}` | 暴露给前端的转换 API 根地址，仅填写协议、主机和可选端口（1–65535）。协议和主机名统一转为小写。HTTPS 要求合法域名，HTTP 仅允许 `127.0.0.1` 或 `localhost` |
| `TRUSTED_PROXY_CIDR` | 空 | `init` 首次在 Compose 目录中探测默认网桥网关，探测失败须显式指定。非 Compose 目录首次初始化（含空文件、仅注释或示例镜像占位符）默认使用 `127.0.0.1/32`。仅当原 `SUBWEB_IMAGE` 含有效的不可变摘要时视为已安装并保留原设置。已有可变标签、畸形引用或占位符时请用 `--image` 提供有效镜像，未指定代理地址时重新按首次安装处理。空值禁用转发头。仅接受单个 IPv4 `/32` 或 IPv6 `/128`，IPv4 映射地址如 `::ffff:172.18.0.1/128` 按 IPv4 单地址匹配。宽网段、无前缀地址或列表会使初始化和启动失败。启动后用 `doctor`、`verify` 复核 |
| `CUSTOM_BACKEND_ENABLED` | `true` | 是否允许用户指定自定义转换后端。保持兼容默认值。公开站点若无需此功能，建议设为 `false`，降低本站短链被用作外部后端跳转入口的风险 |

例如，工作台位于 `https://sub.example.com:8443`，后端位于 `https://api.example.com:8443`，短链位于 `https://s.example.com:8443`。域名字段只写主机名，公开地址才带协议与端口。

```dotenv
APP_DOMAIN=sub.example.com
APP_ORIGIN=https://sub.example.com:8443
API_DOMAIN=api.example.com
API_URL=https://api.example.com:8443
SHORT_DOMAIN=s.example.com
SHORT_ORIGIN=https://s.example.com:8443
```

这只是地址片段。若未启用短链，可省略最后两行。对外地址和回环转发端口 `SUBWEB_PORT` 相互独立。非标准端口还需调整 [Nginx 监听与跳转](deployment.md#反向代理与端口)。

### 短链和托管开关

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `SHORT_LINKS_ENABLED` | `true` | 直接运行服务或旧配置未指定此项时默认开启。非交互式 `subweb init` 遇到缺失、空白或仅有注释的 `.env` 时按首次安装处理，省略 `--short-links` 会写入 `false` |
| `SHORT_DOMAIN` | 短链开启必填 | 短链跳转域名（须区别于 `APP_DOMAIN` / `API_DOMAIN`） |
| `SHORT_ORIGIN` | `https://${SHORT_DOMAIN}` | 启用短链时生成公开地址的 HTTPS 源。须匹配 `SHORT_DOMAIN`，端口为 1～65535，不接受凭据、路径、查询或片段，默认 443 不显示 |
| `SHORT_LINK_TTL_SECONDS` | `7776000` | 短链有效期，默认 90 天。启用短链时可设为 60–31536000 秒 |
| `SHORT_LINK_MAX_ACTIVE` | `100000` | 最多允许的有效短链数，范围 1–10000000。新建时统计所有未过期链接，包括永久、别名和已导入的短链。达到上限时返回 503 `short_capacity`。调低上限不会删除旧链接 |
| `SHORT_LINK_DAILY_LIMIT` | `50` | 每个客户端在长窗口内的短链创建配额，范围 1–10000 |
| `SHORT_LINK_DAILY_WINDOW_SECONDS` | `86400` | 短链创建长窗口的秒数，范围 1–86400 |
| `SHORT_LINK_DAILY_MAX_KEYS` | `65536` | 长窗口的活跃客户端容量，范围 1–262144。另保留等容量的历史。两张表同时达到上限时，新客户端在最早窗口释放前可能收到 429，已有客户端的计数继续有效。进程重启会清空计数 |
| `IP_HASH_SECRET` | 短链开启必填 | 64 位小写十六进制 HMAC 密钥，用于匿名化限流键。关闭短链后也不能保留全零占位值 |
| `TURNSTILE_ENABLED` | `true` | 创建短链前是否校验 Cloudflare Turnstile |
| `TURNSTILE_SITE_KEY` / `TURNSTILE_SECRET_KEY` | 开启必填 | Turnstile 站点公钥与服务端密钥 |
| `MANAGED_SUBSCRIPTIONS_ENABLED` | `false` | 是否启用托管订阅 |
| `MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN` | 开启必填 | 64 位小写十六进制托管管理令牌，拒绝全零占位值 |
| `MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS` | `false` | 是否允许上游失败时回退至最近一份不超过 512 KiB 的成功快照 |

`subweb init --short-links=false --turnstile=true` 会预存启用偏好和整对密钥。首次配置时用 `--turnstile-site-key` 指定站点公钥，配合 `--turnstile-secret-stdin` 从标准输入读取一行服务端密钥。已有配套密钥可以复用，更换公钥时必须同时提供对应的服务端密钥。缺少任一项会终止初始化。仅关闭短链会保留原有偏好和密钥，显式关闭 Turnstile 也不会清除已保存的密钥。

### 转换额度与超时

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `CONVERSION_RATE_LIMIT` | `20` | 每个客户端在转换限流窗口内可发出的请求数，范围 1–10000 |
| `CONVERSION_RATE_MAX_KEYS` | `16384` | 转换限流每张表最多跟踪的来源数，范围 1–262144。两张表都满时，另外提供 1024 个临时准入位。冷却时间按窗口时长除以配额向上取整，最短 5 秒，最长为窗口时长。准入位冷却后可供新来源使用，原来源的滚动计数独立保留。额外历史最多记录 65536 个来源，超过时对未完整记录的来源持续执行冷却间隔，直到相关窗口结束 |
| `CONVERSION_RATE_WINDOW_SECONDS` | `60` | 转换限流窗口的秒数，范围 1–86400 |
| `CONVERSION_MAX_CONCURRENCY` | Compose `4`，独立运行 `8` | 转换与托管刷新共用的并发上限，范围 1–256。单来源上限为 3 时，Compose 有 3 个共享槽位，独立运行有 6 个。调高并发前请核对[内存与磁盘用量](operations.md#内存与磁盘用量) |
| `CONVERSION_MAX_CONCURRENCY_PER_IP` | `3` | 单个客户端的并发上限，范围 1 至全局并发上限。未填写时默认值会随更低的全局上限下调 |
| `CONVERSION_MAX_REQUEST_BYTES` | `16384` | `/sub` 原始查询字符串的字节上限，可设为 1024–1048576。内置后端的链接生成、诊断和短链创建按浏览器序列化后的查询串计数，单引号 `'` 编为 `%27`，诊断还计入 `&inspect=1`。反向代理需支持相应长度的请求行 |
| `CONVERSION_MAX_RESPONSE_BYTES` | `8388608` | 上游 HTTP 响应的压缩线缆字节与解压后字节分别受此上限约束，按字节填写，范围 65536–33554432（64 KiB 至 32 MiB）。单份订阅或远程规则列表还受 4 MiB 上限约束，取两者较小值 |
| `CONVERSION_REQUEST_TIMEOUT_MS` | `12000` | 单次上游抓取超时，可设为 1000–60000 毫秒 |
| `CONVERSION_DNS_TIMEOUT_MS` | `2500` | 单次 DNS 查询超时，可设为 250–15000 毫秒 |
| `CONVERSION_CONNECT_TIMEOUT_MS` | `5000` | 单次连接超时，可设为 500–30000 毫秒 |

## 限流与并发

限流按规范化后的客户端地址计算。IPv4 和对应的 IPv4 映射 IPv6 地址共享配额，原生 IPv6 地址按 /64 前缀共享配额。

| 操作 | 默认额度 | 额外约束 |
| --- | --- | --- |
| 转换与托管拉取 | 每客户端 20 次 / 60 秒 | IPv6 每个 `/48` 另共享两倍转换配额。并发默认每来源 3 路，Compose 总量 4 路，独立服务 8 路 |
| 托管管理 API | 每客户端 30 次 / 60 秒 | IPv6 每个 `/48` 另共享 60 次 / 60 秒。管理员、持有者读取、撤销分别使用独立的 8 路 JSON 读取池 |
| 创建短链 | 每客户端 10 次 / 10 分钟，50 次 / 24 小时 | IPv6 每个 `/48` 另限 20 次 / 10 分钟 |
| 解析短链 | 每客户端 60 次 / 10 秒 | IPv6 每个 `/48` 另限 120 次 / 10 秒 |
| Turnstile 验证 | 每客户端 30 次 / 10 分钟 | IPv6 每个 `/48` 另限 60 次 / 10 分钟。每实例最多同时 8 次，每秒最多 30 次 |

短链创建通过链接、别名初检和必要的人机验证后，才检查两个创建窗口。`SHORT_LINK_DAILY_LIMIT` 和 `SHORT_LINK_DAILY_WINDOW_SECONDS` 只影响长窗口。限流按滚动窗口统计，跨过零点或从溢出表回到常规表都不会清零。每次放行都在完整滚动窗口内受限。配额不超过 128 时逐次释放，配额更大时每组最多合并 `ceil(配额 / 128)` 条记录，按组内最后一次放行时间释放，部分额度可能稍晚恢复。写入前已计数，筛选正则编译失败、容量已满或别名冲突也会占用配额。

创建、跳转和验证分别检查各自的全部额度，任一额度不足时不扣减该操作的其他额度，返回 429。验证失败仍消耗验证次数，不占创建额度。多个额度同时不足时，`Retry-After` 取本次操作被拒额度中的最长剩余等待秒数。等待期间若有其他请求占用共享额度，重试仍可能受限。进程重启会清空这些计数，数据库中的有效短链上限仍生效。

### 并发调度和请求时限

并发上限为 `C`，单来源上限为 `P`，以下除法均向下取整。若 `C ≤ 2`，所有槽位共享。否则共享容量为 `S = max(P, C-max(2, C/3))`。当 `S = C` 时，回访专用准入名额为 0。

共享容量用满后，仅接纳当前没有在途请求的新来源或合格回访来源。新来源可用满剩余容量。最近 10 分钟内有两次成功且间隔至少 1 分钟的来源符合回访条件，回访来源在共享区以外最多同时占用 `min(max(1, C/4), max(1, C-S-1))` 个槽位。系统最多记录 4096 个来源。单来源上限为 3 时，总容量 4、8、12、16 分别对应 1、1、3、4 个回访名额。

原生 IPv6 同一 `/48` 的在途转换还共享单来源并发上限。共享区满后，已有在途请求的 `/48` 无法再进入保留区，避免轮换 `/64` 独占实例。IPv4 保留原有单地址行为。

托管创建与轮换严格使用 `CONVERSION_MAX_REQUEST_BYTES` 作为查询串上限，低于 16 KiB 的配置也生效。JSON 请求体上限为 `16 KiB + 6 × 查询串上限`。读取槽位在解析 JSON 前取得，JSON 解析返回后立即释放，不覆盖转换或数据库操作。已通过 Bearer 鉴权的管理员创建、持有者状态及轮换、删除操作分别使用独立的 8 路读取池。后两类读取另限每 IP 和每个 IPv6 `/48` 同时最多 2 路，读取池繁忙时返回 `503 busy`，附带 `Retry-After: 5`。

转换和诊断的整体时限为 30 秒或单次抓取时限加 5 秒，取较长者。DNS 和连接阶段也受各自的时限约束。多源订阅最多同时抓取 4 个来源，后续来源会等待前面的抓取完成，因此共享的剩余时间可能不足以用完单次抓取时限。部署自定义反向代理时，读取超时需覆盖实际配置的整体时限。

## 解析与输出预算

这些固定预算限制单份输入和单个节点的复杂度。超限可能返回解析错误或拒绝该节点，错误不包含原始字段值。

| 范围 | 上限 |
| --- | --- |
| 订阅 YAML 展开 | 400,000 个节点、35,000 个容器、16 MiB 标量、64 层深度，别名重复计费且另限 16,000 个展开节点和 4,000 个展开容器，merge 键贡献最多 50,000 次 |
| 保留的原生 Mihomo DNS | 40,000 个节点、5,000 个容器、8 MiB 字符串、64 层深度，结构化提取的 hosts 另计 |
| Clash 规则集 YAML 建树 | 150,000 个节点、64 层深度、2,000 个别名，payload 展开后最多 4 MiB |
| 单节点 ALPN | 32 项 |
| 传输头与插件选项 | 各 64 个键，每个 HTTP 头最多 32 个值 |
| HTTP 路径与 h2/http host 列表 | 各 64 项 |
| WireGuard | 16 个本地地址、256 个 peer、每个 peer 和扁平列表各 256 个 AllowedIP |
| XHTTP extra 与递归插件选项 | 512 个元素、16 层、64 KiB 标量字节，键也计入字节预算 |
| 转换合并后的 XHTTP extra 与插件选项 | 所有节点累计最多 8 MiB，键与字符串值均计费 |
| URI extra JSON | 反序列化前最多 64 KiB、256 个容器、2,048 个 token、16 层 |
| 渲染输入与输出 | 输入最多 200 万个计费节点、64 MiB 标量，单次输出最多 64 MiB |
| URI 列表输出 | Base64 编码前最多 48 MiB，编码后最多 64 MiB，单节点 URI 另有限额 |
| 静态组正则 | 每个选择器最多 128 个分段，单正则最多 4,096 字节，请求共享编译次数和执行预算 |

合法锚点与 merge key 保留原有优先级。达到 128 KiB 的订阅 YAML，其建树、解码与 profile 提取阶段与 Clash YAML 规则集共用进程内的单槽队列，等待计入原请求时限并可取消。小 YAML 和网络抓取不占用该队列。大 JSON 使用独立的解析队列。默认不保留原生 DNS 时，源 profile 提取后释放原生 DNS 映射。

YAML 输出达到 20,000 个节点时采用逐集合编码，保持标量类型、空集合、控制字符、非 UTF-8 二进制字符串和合法 60 层嵌套的语义。渲染预算的内部反射遍历深度为 160，包含 Go 接口和指针包装，输入 YAML 的语法深度限制仍为 64。超出输出或渲染预算返回 `422 config_invalid`。

上游仅接受单层 `gzip` 或 `identity` 内容编码，跨多个响应头汇总检查，不接受重复 gzip 或未知编码。gzip 仅接受一个完整成员，额外成员或尾随数据按上游错误拒绝。压缩线缆与解压结果分别限额，取消和超限同时发生时仍拒绝超限响应。

### 转换资源边界

解析和渲染之前对所有源合计计费，节点字符串最多 16 MiB、集合元素最多 200,000 项，XHTTP extra 与插件参数另有 8 MiB 聚合预算。超限会返回 `422 config_invalid`。字符串通过 YAML 别名重复使用时，每次引用都计入预算。

单节点最多 32 个证书公钥指纹，全部 WireGuard peer 的 AllowedIPs 合计最多 1,024 项，HTTP header 值合计最多 256 项。单条异常节点会被跳过并记录有界诊断。DNS hosts 合计最多 4 MiB。源 JSON 和 YAML 的结构、解码容器、merge 工作量均有独立上限，结构超限仍按既有订阅解析错误处理。

按内存上限选择可选 Go 软限制的方法见[运维手册](operations.md#内存与磁盘用量)。

## 前端运行期配置

应用域名的 `/conf/config.js` 在页面加载时设置 `window.__SUBWEB_CONFIG__`。脚本缺失、字段缺失或字段类型不符时，前端使用下表回退值。整份配置的类型不正确时，前端回退到默认配置。

| 字段 | 服务端来源 | 前端回退 |
| --- | --- | --- |
| `apiUrl` | `API_URL`，未设置则使用 `https://${API_DOMAIN}` | 空字符串，需要配置转换后端 |
| `shortLinksEnabled` | `SHORT_LINKS_ENABLED` | `false` |
| `managedLinksEnabled` | `MANAGED_SUBSCRIPTIONS_ENABLED` | `false` |
| `managedSnapshotsEnabled` | `MANAGED_SUBSCRIPTIONS_ALLOW_SNAPSHOTS` | `false` |
| `customBackendEnabled` | `CUSTOM_BACKEND_ENABLED` | `true` |
| `turnstileSiteKey` | 短链和 Turnstile 同时开启时取 `TURNSTILE_SITE_KEY` | 空字符串 |
| `conversionMaxRequestBytes` | `CONVERSION_MAX_REQUEST_BYTES` | 未设置，生成链接时不执行这项客户端字节上限预检 |

在本地将 `API_URL` 设为 HTTP 回环地址时，`/sub` 允许 `http://localhost` 和 `http://127.0.0.1` 上任意端口的页面跨域调用，方便前端开发服务器使用独立端口。仅在可信开发环境中启用。生产环境请使用 HTTPS。自定义 HTTP 回环后端仍可生成转换链接。页面仅向内置后端发送诊断请求。内容安全策略（CSP）的 `script-src`、`frame-src` 默认只允许同源，`connect-src` 还允许配置的 `API_URL`。仅当短链和 Turnstile 都开启时，这三条指令才会同时放行 `https://challenges.cloudflare.com`。只在 `API_URL` 明确配置 HTTP 回环时放行该地址和端口。开启自定义后端不会额外放行其他 HTTPS 地址或回环端口。请求 Host 允许一个 FQDN 尾点，配置中的域名仍须省略尾点。生成短链时，配置的内置后端可以使用本地 HTTP。自定义后端必须启用且使用 HTTPS、合法的多段 ASCII 域名和 1 至 65535 的端口，不接受 IP 字面量、账号密码或片段。转换路径必须以 `/sub` 结尾，不能含重复斜杠或相对路径。自定义后端填写基础地址，页面会追加 `/sub`。路径里的空格、不换行空格（U+00A0）和全角空格（U+3000）分别编码为 `%20`、`%C2%A0` 和 `%E3%80%80`。目标链接编码后最长 8192 字节。页面仍拒绝主机或查询串中的裸空白。

客户端直拉模式要求 HTTPS 订阅域名，域名标签只允许字母、数字与不在两端的连字符，至少两段且末段不能为纯数字，不能使用 IP 地址或尾点。内置服务端拉取订阅与远程规则只允许 HTTPS 443，拒绝非公网地址、IPv4 映射的 IPv6 地址及含反斜杠的歧义地址。单标签主机及 `.local`、`.internal`、`.localhost`、`.home.arpa` 在 DNS 查询前拒绝，公网 IP 仍按地址策略校验。来源和规则地址各不超过 4096 字节。页面预检字面地址，实际 DNS 结果仍由服务端校验，过滤非公网地址后仅固定拨打可用的公网地址。

内置后端对订阅、配置与规则下载额外拒绝 [Azure 平台虚拟地址](https://learn.microsoft.com/en-us/azure/virtual-network/what-is-ip-address-168-63-129-16) `168.63.129.16/32`，包括直接输入和 DNS 解析结果。页面预检同步拦截该字面地址。已有的 `169.254.0.0/16` 覆盖 [AWS](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instancedata-data-retrieval.html)、[Google Cloud](https://cloud.google.com/compute/docs/metadata/overview)、[Azure](https://learn.microsoft.com/en-us/azure/virtual-machines/instance-metadata-service) 和 [Oracle Cloud](https://docs.oracle.com/en-us/iaas/Content/Compute/Tasks/gettingmetadata.htm) 使用的元数据地址 `169.254.169.254`。`100.64.0.0/10` 覆盖[阿里云 ECS](https://www.alibabacloud.com/help/en/ecs/user-guide/view-instance-metadata) 的 `100.100.100.200`。`192.0.0.192` 已由 `192.0.0.0/24` 拦截。

由内置后端拉取订阅时，页面在生成转换链接前会去掉订阅地址的本地标签（如 `#HK`），服务端直接收到此类地址时也会在拉取前去掉标签。4096 字节按去掉标签后的地址计算。节点分享链接中的名称和地址中已编码的 `%23` 会保留。客户端直拉、自定义后端的订阅地址及使用中的远程规则地址均不接受片段，包括单独的尾部 `#`。

前端对包含、排除正则做浏览器语法预检。浏览器和服务端支持的语法有所不同，语法提示不会阻止生成链接。单条表达式超过 4096 字节或含控制字符时，页面会展开高级选项并标记对应输入框。客户端直拉与目标或列表模式冲突时会标记相应控件。短链只对内置转换后端的筛选表达式做服务端编译校验，客户端直连模式跳过该校验。托管、诊断和短链请求收到 429 或 503 时，页面按 `Retry-After` 显示建议等待的分钟数，向上取整。

## `/sub` 查询参数

请求 `GET /sub`，使用 API 域名或正确的 Host 头。把节点 URI 或多来源列表作为一个 `url` 参数编码一次，特别注意 `#`、`+`、`&` 和分隔符。可先运行[合成节点示例](../README.md#转换示例)。真实订阅地址可能携带凭据，不要把它们放进公开命令、截图或共享历史中。

| 需求 | 组合 | 结果 |
| --- | --- | --- |
| 先看诊断 | `target=singbox&inspect=1` | JSON 计数、告警与过滤原因 |
| 获取完整配置 | `target=clash&preserve=1` | Mihomo YAML，尽可能保留源 DNS 和 ECH |
| 仅导出节点 | `target=clash&list=true` | 不输出全局 DNS 和分流规则 |
| 按客户端直拉 | `target=surge&ver=6&mode=provider` | 生成引用单个 HTTPS 来源的配置，客户端再下载订阅 |

上表省略必填的 `url`。同一目标可能有两种工作方式，切换 `mode` 或 `list` 前请看对应限制。

### 参数表

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `target` | 必填 | `clash`、`stash`、`surge`（配合 `ver=6`/`ver=4`）、`quanx`、`loon`、`singbox`、`surfboard`、`shadowrocket`、`v2rayn`、`v2rayng`、`mixed`、`clashr`、`quan` |
| `ver` | `6` | `target=surge` 时用 `4` 或 `6` 选择版本。其他目标无需填写 |
| `url` | 必填 | 一个或多个 HTTPS 订阅地址或代理节点 URI（用 `\|` 或换行分隔，最多 10 个）。单独输入 HTTP(S) 代理时，请写明端口和认证信息，可附加 `#节点名称` |
| `config` | 空 | 可选的社区 `.ini` 分流配置 HTTPS URL，支持常见的 `ruleset` 和 `custom_proxy_group` 指令。五个分享链接目标也会下载并检查配置。其他目标指定 `list=true` 时忽略 |
| `filename` | 空 | 下载文件名。经 `sanitizeFilename` 去除首尾空白、控制字符和不可用符号，按 UTF-8 编码写入 `Content-Disposition` 的 `filename*`。清理后为空时优先使用上游标题 |
| `preserve` | `true` | 尽量保留订阅源的 DNS 与 ECH，传 `0`/`false` 禁用 |
| `strict` | `0` | 在 Studio 勾选「严格保留 DNS 分流」等价于 `strict=1`，也可传 `true`。启用 `preserve` 时，Clash、Stash、ClashR、sing-box、Surge、Loon、Quantumult X 和 Surfboard 的完整配置遇到[不兼容的 DNS 设置](#近似转换与严格拒绝)会返回 422 `dns_incompatible` |
| `rule_set` | `0` | 传 `1` 仅对使用内置规则的完整配置生效。Mihomo 使用 `.mrs`，sing-box 使用 `.srs`，Stash 使用 YAML 规则提供者。节点列表、自定义 `config` 和其他目标忽略此项 |
| `mode` | 空 | 传 `provider` 时仅支持 Mihomo、Stash、Surge 6 完整配置及 HTTPS 订阅地址，Surge 6 限一条。目标不支持、指定节点列表或 Surge 6 多源时返回 400 `provider_unsupported`。非 HTTPS 或格式无效的地址返回 400 `invalid_url`。自定义规则的策略组若使用节点选择器，会接入整份订阅。仅引用内置策略或其他策略组的成员保持原样。服务端无法对客户端获取的节点执行筛选、重命名、排序或连接参数覆盖 |
| `include` / `exclude` | 空 | 用 `regexp2` 正则包含或排除节点（支持 `(?!...)` 负向先行断言，单次匹配超时 50 ms，筛选与 INI 组匹配共享 250 ms 累计预算，筛选超时返回 400 `regex_timeout`）。纯空白视为未设置，非空正则的首尾空格保留 |
| `emoji` | `true` | 按节点名称添加地区旗帜 Emoji。完整地名不区分大小写，独立代码只识别大写形式，如 `HK01`、`US-West`。小写 `hk01`、`jp01` 不触发，香港节点分组与旗帜共用判断 |
| `udp` | 不覆盖 | 请求开启或关闭节点的 UDP 转发，能否生效取决于目标客户端与协议 |
| `scv` | 不覆盖 | 设为 `true` 时跳过 TLS 证书验证，`false` 时启用验证 |
| `tfo` | 不覆盖 | 显式开启或关闭 TCP Fast Open |
| `sort` | `false` | 按处理后的节点名称排序，先忽略大小写，名称相同时再按原始大小写排序 |
| `list` | `false` | 仅输出节点列表，省略完整配置中的 DNS 和分流规则 |
| `append_type` | `false` | 在节点名称前加协议类型标签 |
| `inspect` | `0` | 传 `1` 或 `true` 返回 JSON 格式 X 光诊断报告 |

布尔查询参数接受 `1` / `true` 和 `0` / `false`，英文字母不区分大小写。

### 严格模式与返回状态

严格模式还会拒绝空策略组（422 `config_invalid`）和无法保留的文本拒绝策略（422 `rule_incompatible`）。无法保留的 Snell 复用、AnyTLS 空闲配置、Hysteria2 带宽或跳端口间隔、缺少 TLS 或 REALITY 的 Vision 及无法表达的 ECH 会触发 422 `node_incompatible`。普通模式在转换和诊断中报告相关损失。

跨客户端转换会检查协议、传输、证书固定、协议版本及带宽精度等条件。普通模式会过滤不兼容的节点，诊断的 `filteredNodes` 列出原因，相同告警合并计数。全部节点因此被过滤时，转换通常返回 400 `no_nodes`，错误详情包含首个被跳过的节点名和原因。严格模式优先返回 422 `node_incompatible`，即使还有其他可用节点。用户通过名称筛选排除的节点不触发此错误。

文本目标因字段无法表达而失去所有节点时，普通转换可返回 422 `text_field_invalid`。全部节点因兼容性问题被过滤时，`inspect=1` 仍能报告过滤原因和零输出。其余情况的诊断会执行正式渲染校验。请检查 `outputNodes` 后再决定是否导入。托管订阅对严格模式有[单独约束](#托管订阅)。

### 订阅解析限制

单份订阅最多 4 MiB。原文和 Base64 包装的配置在构建完整对象树前执行相同的结构检查。超限时拒绝整份配置，远程订阅返回 HTTP 502 `parse_failed`，内联来源返回 HTTP 400 `parse_failed`，不回显订阅内容。另有独立的 [DNS 数量与展开限制](#dns-数量与展开限制)。

JSON 的结构预算为 150,000 项。每个对象和数组各计一项，含根容器。sing-box 顶层 `outbounds` 和 `endpoints` 数组中直接出现的无效标量也各计一项，合法节点内的标量字段不占此预算。整份 JSON 最多 1,000,000 个词法单元，实际解码的节点和 DNS 区域另限 35,000 个容器、350,000 个词法单元和 64 层深度。每个键名、标量、对象或数组的起始符和结束符各计一个，分隔符和字符串内部的符号不另计。VMess 分享链接的 JSON 另限 64 KiB、64 个容器、512 个词法单元和 8 层深度，超限时按无效分享链接处理。

Mihomo / Clash 订阅 YAML 最多包含 100,000 个流式集合（`[` 或 `{`）、150,000 个集合内的分隔逗号、150,000 个块式序列条目、200,000 个映射条目和 300,000 个非空内容行。预检忽略注释、引号和块标量文本里的集合符号。普通块式规则中的逗号不消耗流式集合预算。连续流首 BOM 在预检与解码入口统一剥离。修复中途行首 BOM 时，原文与修复结果都要通过预检，块标量里的 BOM 内容按原有语义保留。建树后仍限制单文档、400,000 个节点、深度 64 和 2,000 个别名。中途行首 BOM 导致结构预算超限时返回 HTTP 422 `config_invalid`。

每个 YAML 映射中的显式键必须唯一，嵌套映射和未使用的字段也会检查。标量键按解码后的文本判重，`1` 和 `"1"` 视为同一个键。可以在不同映射中使用同名键，也可以用 `{<<: *defaults, name: local}` 覆盖合并得到的默认值。同一个映射里重复写 `<<` 会被拒绝，如需合并多组默认值，可写成 `<<: [*first, *second]`。键可以是标量或指向标量的别名，不能用序列或映射作键。违反这些规则时整份订阅按无效 YAML 拒绝，远程返回 HTTP 502 `parse_failed`，内联返回 HTTP 400 `parse_failed`。

### 诊断、告警与订阅信息

每个来源最多保留 5000 个有效节点，只有实际截断时才提示 `node limit reached`。多源合并按各来源保留的节点数求和，筛选前超过 10000 个节点时，转换和诊断均返回 HTTP 422 `too_many_nodes`。

诊断报告中的 `filteredNodes` 最多展示前 100 个过滤节点的名称和原因。每个字段以 JSON 转义后 384 字节为上限，计入截断省略号，不含两侧引号。其余节点数量在告警中单列。输入和输出节点数仍按全部节点统计。

工作台的 X 光诊断和 Shadowrocket 的 `STATUS` 行均按 `Asia/Shanghai` 显示套餐到期日。托管管理面板按浏览器本地日期显示托管记录的到期日。

修改来源、目标、规则、筛选条件或后端后，请重新生成链接。旧诊断不会回填，已创建的托管记录仍可单独管理。修改前已提交的短链请求可能仍会完成，清空来源不会删除服务端记录。

每份来源和合并结果最多展示 100 种告警，优先保留转换阶段的告警，同一优先级按出现顺序保留。按完整原文合并计数，单条显示内容含次数最多 1024 字节。超限时另列省略的种类数和出现次数，多源合并时标明相关来源的序号。为限制内存占用，超过 4096 种告警后，省略种类数可能只显示下限，出现次数仍完整统计。

订阅流量响应头 `Subscription-Userinfo` 支持逗号或分号分隔的计数器，以及 `1e+09` 形式的数值。去除两端空格和制表符后，只接受 1–256 个 ASCII 字母、数字、空格、制表符或 `_;,=+.-` 中的字符。`Profile-Update-Interval` 只接受 1–8 位十进制数字。

上游有效 HTTP 头优先。缺少时，转换器会从正文前 4 KiB 内的完整 `#` 或 `//` 注释行读取同名字段，使用相同校验。无效值不参与流量诊断、多源汇总或响应头转发。作为下载文件名的 `profile-title` 还会过滤控制字符和文件名中的特殊字符。

解析和转换时跳过的节点会给出受长度限制的名称和具体原因。已识别但暂不支持的 Mihomo 节点（如独立的 `direct`、`reject`、`dns`、`rematch`、`easytier`）与 sing-box 节点（如 `ssh`、`tor`、`shadowtls`、`shadowsocksr`）会与非法类型区分。sing-box 的 `direct`、`block`、`dns`、`selector`、`urltest` 控制出站不计作订阅节点。因解析失败或节点不兼容而全部被过滤时，普通转换返回 400 `no_nodes`，说明首个丢弃原因。文本字段无法表示时，`filteredNodes` 中返回 `code=text_field_invalid` 和具体中文原因，不包含字段值。严格模式返回 422 `node_incompatible`。

## 节点兼容性

下文说明转换器保留、改写或省略字段的条件。参考内核为 Mihomo v1.19.32 和 sing-box 1.14.9。其他客户端的实现和版本可能不同，需在实际客户端导入验证。

SOCKS4 和 SOCKS4a 节点仅可导出为 sing-box。转到其他目标时会被过滤，不会自动改成 SOCKS5。sing-box 目标不支持 ShadowsocksR 或 Mieru。

### 地址、端口和传输字段

节点和 WireGuard 对端的 `server` 不能含空白或控制字符。Clash、Stash 和 sing-box 可保留合法 IPv6 地址和国际化域名。Mihomo 节点的密码、用户名、UUID、服务器等字段不能使用布尔值。数字型密码仍按原有数字转换处理，需保留前导零时请加引号。`udp`、`tls`、`tfo`、`skip-cert-verify`、`ws-opts.v2ray-http-upgrade` 和 `smux.enabled` 等开关接受 YAML 布尔值和整数。零为关闭，非零为开启。`yes`、`no` 或带引号的字符串会导致跳过该节点并提示字段路径。可选字段的 `null` 通常按缺省处理。Trojan 和 Shadowsocks 必须提供 `password` 键。Trojan 与 `cipher: none` 的 Shadowsocks 接受显式空串和 `null`，其他 Shadowsocks 密码不能为空。为防止扩大路由范围，显式为空的 WireGuard `allowed-ips` 仍按无可用前缀处理。

Mihomo 节点和对端的端口接受 1 至 65535 的整数或整数字符串。跳端口协议可按其规则改用有效的端口范围。转换器不截断小数端口，`ws-opts.max-early-data` 接受非负 32 位无符号整数。字段无效时，普通模式跳过节点并提示字段路径。全部节点不可用时返回 400 `no_nodes`，可用 `inspect=1` 查看原因，严格模式返回 422 `node_incompatible`。

Mihomo 的 `alpn`、`http-opts.path`、`h2-opts.host` 和 `allowed-ips` 使用数组。HTTP 请求头的值使用列表，WS 和 XHTTP 使用标量。输出到 Clash、Stash 和 ClashR 时，H2 只写出 `host` 和 `path`。输入的 `Host` 请求头可以补全缺失的 `host`。其他 H2 请求头或非 GET 方法会导致节点被过滤，严格模式返回 422 `node_incompatible`。sing-box 可保留这些请求头和方法。`reality-opts: null` 表示未启用。空对象或只写了 `short-id` 的配置缺少 `public-key`，会被过滤。

Clash 导出 XHTTP 时，`mode` 可留空或使用 `auto`、`packet-up`、`stream-up`、`stream-one`，区分大小写。读取 Mihomo 时会统一传输名称的大小写，Snell 的标量 `obfs-opts: HTTP` 会转成 `obfs-opts: {mode: http}`。启用 `ws-opts.v2ray-http-upgrade-fast-open` 后，Clash 会保留该选项，其他目标会提示省略，严格模式返回 422。解析 VMess JSON 时，`tls` 支持布尔值和字符串，`alpn` 支持列表，`splithttp` 按 `xhttp` 处理。

分享链接查询串中的 `+` 按原字符读取，空格请写为 `%20`。兼容旧链接中用 `+` 表示 ECH PEM 首尾标记空格的写法。WireGuard 链接的 Base64 私钥可以含有未转义的 `/` 和 `+`。sing-box WireGuard 首个对端可用顶层字段补全端点，其余对端独立解析。已识别协议的无效节点计入诊断的过滤列表。INI 节点按名称报告，无法解析的分享链接按订阅内的有效协议行序号（如 `URI #2`）报告，不回显原链接、片段或查询值。单个来源最多保留 100 条过滤样例，输入和丢弃总数按实际节点计。

导入完整的 Mihomo 配置时，`tun`、`sniffer`、`listeners`、`experimental`、`sub-rules` 和 `profile` 等客户端运行段落不会随订阅输出。转换和诊断会列出已省略的顶层段落。

直接输入带认证信息且显式标注有效端口（例如 `:443`）的 HTTPS 根路径地址时，转换器会按 HTTPS 代理节点解析。无论是否附有 `#节点名称`，诊断都会提示这一判定。服务端抓取的订阅地址须为无需内嵌账号密码的公网 HTTPS。

### INI 与 Mieru

Clash 和 Loon 格式之间往返会保留 Mieru 的 `traffic-pattern` 和 `handshake-mode`。流量模式按 Mieru 的 Base64 编码和协议结构校验。握手模式接受 `HANDSHAKE_DEFAULT`、`HANDSHAKE_STANDARD` 和 `HANDSHAKE_NO_WAIT`。Loon 侧仅验证文本往返，未验证原生客户端是否应用这些选项。

INI 的 `transport` 忽略首尾空格和大小写。Mieru 的传输类型单独处理，UDP 不会改写为 TCP。Clash 的 Mieru 节点只能使用单个 `port` 或一个连续的 `port-range`，例如 `1000-2000`。不能同时设置两项，也不能在范围中加入空格或逗号。`transport` 接受 TCP 和 UDP，忽略大小写，统一以大写输出，默认 TCP。`multiplexing` 可留空，或使用区分大小写的 `MULTIPLEXING_DEFAULT`、`MULTIPLEXING_OFF`、`MULTIPLEXING_LOW`、`MULTIPLEXING_MIDDLE`、`MULTIPLEXING_HIGH`。Stash 仍不输出 Mieru，Loon 仅支持单个 TCP 端口。

在 Surge 的未加引号的 `alpn` 列表中，`h2,h3,http/1.1` 可按三个协议读取。遇到不符合协议标识格式的续项时停止收集，保留节点所需的位置式参数。

### TLS、ECH 和指纹

Mihomo 源只有在 `ech-opts.enable` 为 `true` 或非零整数时才启用 ECH。显式关闭或省略开关时，残留的 `config` 和 `query-server-name` 不会开启 ECH 或 TLS。`preserve=0` 会移除 ECH，保留节点本身需要的 TLS。启用保留时，是否输出静态 ECH 取决于目标客户端和协议。Clash 和 Stash 的静态 ECH 配置须为非空标准 Base64 或 ECH CONFIGS PEM。仅启用 ECH 而未提供配置时仍可用 DNS 发现。显式提供空配置且无查询域名时会过滤该节点。分享链接中只有支持写入 ECH 参数的协议可保留配置或查询域名。VMess JSON、仅含 ECH 开关的分享链接、Loon、Quantumult X、Surfboard、Surge 4 和 ClashR 无法表达此设置，转换时会过滤相关节点并说明原因。

sing-box 会过滤要求额外 TLS 的 Shadowsocks 节点，插件内部的 TLS 选项独立处理。保留 ECH 时，Shadowsocks 和 Snell 均无法写入顶层 TLS/ECH，含静态 ECH 的节点会被过滤。检查报告只把实际写出 ECH 的节点计入 `echOutputNodes`。Surge 6 仅保留有效的非空静态 Base64 ECH 配置，支持 Trojan、Hysteria2、TUIC、AnyTLS 及已启用 TLS 的 VMess、HTTP 和 SOCKS5。仅有 `query-server-name`、仅打开开关、配置为空或协议无法携带 ECH 时会过滤节点并提示原因，严格模式返回 422 `node_incompatible`。文本配置会清理名称中的注释标记并同步更新引用，无法安全表示的未加引号字段会导致该节点被过滤。分享链接的服务器地址只接受 IP 和安全的 DNS 主机名（标签可含下划线），URI 地址中的 IPv6 必须加方括号。Hysteria2 跳端口的 `443,5000:6000` 会规范化为 `443,5000-6000`。SS 的 SIP003 插件选项支持分号或 `%3B` 分隔，非法百分号转义仍报错。

YAML 的证书指纹及分享链接的 `pinSHA256` 接受 64 位十六进制和冒号分隔形式，输出统一为小写、无冒号的 SHA-256。长度或编码无效会过滤节点并告警。Stash 的证书固定使用 `server-cert-fingerprint`，Clash 使用 `fingerprint`。Stash 的 TUIC 节点使用 token 时输出版本 4，使用 UUID 和密码时输出版本 5。Clash 和 Stash 要求 TUIC 心跳能精确表示为正整数毫秒，不符合的节点会被过滤。Hysteria v1 没有提供带宽时，Clash、Stash 和 sing-box 采用上行 10 Mbps、下行 50 Mbps。

sing-box 启用 `utls` 且未指定指纹时，转换器会写明其默认指纹 `chrome`。TLS 握手超时 `handshake_timeout` 须为有效时长字符串，只写回 sing-box。默认 TLS 引擎 `go` 可省略。其他引擎、客户端证书和密钥（包括本地路径和内联内容）会省略并按字段名提示，严格模式返回 422。转换器不会读取本地证书或密钥文件。

sing-box 1.14.9 的 TUIC、Hysteria、Hysteria2 和 V2Ray QUIC 传输在发起连接时无法使用 uTLS 或 REALITY。转换到 sing-box 时，这些节点及未启用 TLS 的节点会省略无法应用的 `client-fingerprint` 并提示。QUIC 传输若依赖 REALITY，整个节点会被过滤。两种情况在严格模式下都返回 422 `node_incompatible`。

sing-box 的 Snell v4 可使用 HTTP 或 TLS 混淆。VMess、VLESS 和 Trojan 的 `quic` 传输要求 TLS。TUIC 的 `udp_over_stream=true` 与非空 `udp_relay_mode` 互斥。同格式转换保留 TLS 版本、密码套件、曲线、SNI 禁用和分片选项，以及 gRPC 和 HTTP 计时器、VMess 填充设置与 AnyTLS 的 `client_metadata`。启用 ECH 时，显式低于 1.3 的 `min_version` 会升至 1.3 并提示，严格模式拒绝。若 `max_version` 低于 1.3 则过滤该节点。sing-box 无法保留 REALITY 的 `spider-x`，转换时会提示，严格模式拒绝。

Loon 的 `tls-cert-sha256` 与 `tls-pubkey-sha256` 使用十六进制 SHA-256 摘要，同时配置时优先使用公钥摘要。转换为 sing-box 时公钥摘要写为 Base64。转换到 Loon 时仅支持单个公钥摘要。Surge 6 和 Surfboard 使用 `server-cert-fingerprint-sha256` 保留证书指纹。Surfboard 从 mobile-2.31.1 起支持此参数，转换器为 Hysteria2、Trojan、启用 TLS 的 VMess、HTTPS 和 SOCKS5-TLS 写出单个 64 位十六进制摘要。[Surfboard 变更记录](https://getsurfboard.com/docs/changelog) · [Hysteria2 参数](https://getsurfboard.com/docs/profile-format/proxy/external-proxy/hysteria2)

### 加密、协议与插件

Clash 和 Stash 保留 `mptcp`，与 sing-box 的 `tcp_multi_path` 相互转换。Stash 不输出 `smux`、`reality-opts.spider-x` 和 `xhttp-opts`。ClashR 不输出 `mptcp`、`smux`、`ip-version`、`client-fingerprint`、`interface-name`、`routing-mark` 等附加选项。转换和诊断会列出无法保留的字段，严格模式返回 422 `node_incompatible`。Stash 配置通过 Mihomo 语法校验仍需在目标设备上验证实际效果。

Clash 和 Stash 的 VLESS `flow` 可留空。转换器先去掉首尾空白，将已识别的标准写法转为小写，扩展后缀原样保留。规范化后不足 16 字节的非空值（包括 `vision`、`vision-udp443`）会写入配置。Mihomo v1.19.32 会忽略它们，不会启用 Vision。Stash 输出按 Clash 语法校验，短值的实际行为尚未在 Stash 验证。转换器会给出对应提示，严格模式也允许保留。达到 16 字节时，前 16 字节必须为 `xtls-rprx-vision`。此时节点需要 TCP 和 TLS 或 REALITY，并且不能开启连接复用。sing-box 仍只接受空值或精确的 `xtls-rprx-vision`。

Clash、Stash 和 ClashR 导出 SSR 时分别校验 `protocol`、`obfs` 和 `cipher`，用小写写出支持的值，保留原始参数。SS 的 `obfs` 支持 `http` 和 `tls`，`v2ray-plugin` 支持 `websocket`。YAML 的这两种插件模式会转换成小写。从 SIP003 分享链接转到 sing-box 时按原始大小写校验模式，还支持启用 TLS 的 `mode=quic`。YAML 插件配置不适用这一例外。不支持的值会触发字段告警并过滤该节点，严格模式返回 422 `node_incompatible`。

SIP003 分享链接中的 `simple-obfs` 与 `obfs-local` 使用同一解析方式，保留原始选项以及混淆模式和主机。ClashR 的 Shadowsocks 只接受可转换的 `obfs` 和 `v2ray-plugin` 插件。Clash 和 Stash 读取 sing-box 的 `obfs-local` 或 SIP003 的混淆选项时，遇到无法表示的功能选项会过滤节点。仅影响本地运行的 `v`、`fast-open` 和 `mptcp` 会省略并提示。

sing-box 的 `v2ray-plugin` 使用 WebSocket 时可转为 Clash 和 Stash，默认主机为 `cloudfront.com`、路径为 `/`，默认开启复用。sing-box 原生插件选项出现 `tls` 就会开启 TLS，包含 `tls=false` 与 `tls=0`。导出分享链接时，开启 TLS 写一个裸 `tls`，关闭时省略，WebSocket 复用写一个 `mux=1` 或 `mux=0`。来自分享链接的 `tls` 和 `mux` 按首次出现的值解析，禁用 TLS 时移除开关，禁用复用时保留一个 `mux=0`。链接中 IPv6 区域分隔符只转义一次，如 `[fe80::1%25en0]`。

所有目标会检查以下节点选项。VMess 的 `security` / `cipher` 转为小写，缺省使用 `auto`，另支持 `none`、`zero`、`aes-128-cfb`、`aes-128-gcm` 和 `chacha20-poly1305`。Surge 的 VMess 别名 `chacha20-ietf-poly1305` 在内核配置和分享链接中写为 `chacha20-poly1305`。Hysteria2 混淆仅支持 `gecko` 和 `salamander`，都需要非空密码。开启多路复用时，`smux.protocol` / `multiplex.protocol` 可省略，或使用 `smux`、`yamux`、`h2mux`。

Clash、Stash 和 ClashR 按 [Mihomo 的 Shadowsocks 方法](https://wiki.metacubex.one/config/proxies/ss/) 检查区分大小写的 `cipher` 和 SS2022 密钥。AES 的每段密钥须为对应长度的标准 Base64，ChaCha 只允许单段 32 字节密钥。`chacha20` 和 `aes-128-ccm` 可写入这些目标。

转换到 sing-box 时还会按 1.14.9 的取值范围检查以下字段。

- uTLS 指纹区分大小写，可省略或使用 `chrome`、`firefox`、`safari`、`ios`、`android`、`edge`、`360`、`qq`、`random`、`randomized`、`chrome_psk`、`chrome_psk_shuffle`、`chrome_padding_psk_shuffle`、`chrome_pq`、`chrome_pq_psk`。
- VLESS `flow` 只接受空值或 `xtls-rprx-vision`。带 `-udp443` 后缀的节点会被过滤，以免改变 UDP/443 的行为。
- Shadowsocks 支持 AES-128/192/256 的 GCM、CFB 和 CTR，另支持 `rc4-md5`、`chacha20-ietf`、`xchacha20`、`chacha20-ietf-poly1305`、`xchacha20-ietf-poly1305` 和 `none`。不替换 `chacha20`、`aes-128-ccm` 等不支持的算法。SS2022 的 `2022-blake3-aes-128-gcm` 和 `2022-blake3-aes-256-gcm` 每段密钥 Base64 解码后分别为 16 和 32 字节。`2022-blake3-chacha20-poly1305` 只接受单段 32 字节密钥。

Shadowsocks 的 UDP over TCP 版本以来源为准。[Mihomo](https://wiki.metacubex.one/config/proxies/ss/) 启用时默认为 1，[sing-box](https://sing-box.sagernet.org/en/docs/configuration/shared/udp-over-tcp/) 默认为 2。转为 Clash 或 sing-box 时显式写出版本，SOCKS 的这项设置仅向 sing-box 输出。显式关闭 UDP 时不输出 UDP over TCP。若 Mihomo 的 Shadowsocks 同时启用 UDP over TCP 和 smux，转换到 sing-box 会过滤该节点并说明原因，因为无法同时保留两种功能。传入 `udp=false` 可保留 multiplex 并关闭 UDP。

Surge 和 Surfboard 的 VMess 配置显式写入 `vmess-aead`。该开关只能表示是否使用 AEAD，无法还原旧版 VMess 的具体 `alterId` 数值。Subweb 对 Surge 4、Surge 6 和 Surfboard 将 `zero` 写为 `encrypt-method=none`，过滤无法等价表达的 `aes-128-cfb` 并提示，严格模式返回 422。[Surge 的 VMess 参数表](https://manual.nssurge.com/policies/vmess.html)未列出 `none`，使用前请确认客户端版本支持。Quantumult X 会将 VMess 的 `auto` 映射到 `chacha20-poly1305`，跳过无法表示的端口和进程规则并在诊断中提示。ClashR 也会跳过 `PROCESS-NAME` 规则并提示。

### sing-box 传输与 WebSocket

转换器区分 HTTP 代理的请求参数和节点的 [V2Ray 传输](https://sing-box.sagernet.org/en/docs/configuration/shared/v2ray-transport/)。HTTP 代理的自定义路径仅向 sing-box 输出。Mihomo HTTP 传输的多路径转为 sing-box 时会提示只保留首个路径。非 GET 方法仅在 sing-box 的 HTTP / H2 传输和 YAML 目标的 HTTP 传输中保留。H2 自定义请求头可在 Clash 和 sing-box 中保留，xhttp 自定义请求头仅向 Clash 输出，显式主机优先于头中的 `Host`。目标无法表达所需设置时，诊断会列出被过滤的节点。

sing-box 的 WebSocket `transport.path` 和 Surge 的 `ws-path` 按字面路径处理。导出到支持相应首包设置的 Clash、Stash 或分享链接时，会将字面路径中的 `?` 和 `#` 分别转义为 `%3F` 和 `%23`。例如 `/ws?ed=256&x=1` 的请求路径为 `/ws%3Fed=256&x=1`，重新导入不会生成首包头。分享链接外层还有一次查询参数编码。已转义的路径不会重复转义。

WebSocket 首包设置可在 Clash 和 sing-box 间转换。VMess、VLESS 和 Trojan 分享链接的 WS 路径中，数值型 `ed` 会从路径中移除。正值指定首包大小并使用 `Sec-WebSocket-Protocol`，`ed=0` 不启用首包，也不输出首包头名。输出为 URI 时会把正值 `ed` 写回 WS 路径查询串，自定义首包头无法等价表达时会过滤该节点。

提取 WebSocket 首包设置时，只移除 `ed=<十进制数字>` 参数，其余查询参数的顺序和编码保持原样。分享链接和 VMess JSON 路径会保留查询值末尾的问号、空参数和片段。多个数字项取第一个。sing-box 同时指定 `max_early_data` 和路径参数时，导出到 Clash 和分享链接以非零的显式大小为准，分享链接先转义剩余字面路径中的 `?` 和 `#`，再写入一次 `ed`。Stash 可保留字面路径，仍会过滤需要首包设置的节点。Hysteria2 分享链接省略上传、下载带宽和跳端口间隔时，诊断会标明 `UpMbps`、`DownMbps`、`HopIntervalSeconds` 中受影响的字段。Quantumult X 及旧版 Quantumult 会过滤 Hysteria2 节点。

### UDP 与包编码

从 Mihomo 导入 Shadowsocks、ShadowsocksR、Trojan、VMess、VLESS、SOCKS5、Snell、AnyTLS、Mieru 和 WireGuard 时，省略 `udp` 表示适配器默认关闭 UDP。转回 Clash 或 Stash 时保留省略或明确写入 `false`。Stash 仍不支持 Mieru。节点声明的布尔值会保留，请求中的 `udp` 参数优先。Mihomo 的 `smux` 默认可独立提供 UDP，Clash 输出保留 `smux.only-tcp`，请求关闭 UDP 时同时限制复用层。节点开启 UDP 且 `smux.only-tcp` 为真时，sing-box 无法将复用范围限制为 TCP，普通模式点名提示，严格模式返回 422。

转 sing-box 时，可限制网络的协议使用 `network: tcp`。AnyTLS 和 WireGuard 无法限制为仅 TCP。转文本配置时按目标写入 `udp=false` 或 `udp-relay=false`。目标无法表达关闭 UDP 时（包括上述 sing-box 例外、Surge 的 Trojan 和 VMess、纯分享链接），普通模式保留节点并点名提示，严格模式返回 422 `node_incompatible`。仅支持 TCP 的早期 Snell 版本无需额外开关。

显式设置 UDP 时，Surge 6、Surge 4 兼容格式和 Surfboard 为 Shadowsocks 与 SOCKS5 写入 `udp-relay`。Surfboard 还为 VMess、Trojan 和 Hysteria2 写入该选项。Surge 的 VMess 和 Trojan 由客户端处理 UDP，显式请求关闭时会提示无法用该参数关闭。普通 HTTP 和 HTTPS 代理请求开启 UDP 时也会提示不支持。详见 [Surge UDP 手册](https://manual.nssurge.com/policies/udp.html)、[Surfboard 更新记录](https://getsurfboard.com/docs/changelog)和 [Hysteria2 参数](https://getsurfboard.com/docs/profile-format/proxy/external-proxy/hysteria2)。

VMess 和 VLESS 的 UDP 包编码支持 `xudp` 和 `packetaddr`。Mihomo 的 `packet` 别名在 sing-box 和分享链接中转为 `packetaddr`。未知值会被省略并提示，未设置时沿用目标默认值。参见 sing-box 的 [VMess](https://sing-box.sagernet.org/en/docs/configuration/outbound/vmess/#packet_encoding) 和 [VLESS](https://sing-box.sagernet.org/en/docs/configuration/outbound/vless/#packet_encoding) 说明。

sing-box 的 VLESS 出站省略 `packet_encoding` 或设为 `null` 时沿用默认 `xudp`，显式写 `""` 表示禁用包编码。只有 sing-box 目标会保留这一空字符串。其他目标（含 Mihomo 和分享链接）会省略该设置，在诊断中提示改用客户端默认值。VMess 的空字符串与缺省等价。

Subweb 可读回 VLESS 链接的 `packetEncoding` 查询参数和 VMess 分享 JSON 中的同名扩展字段。未设置时省略该字段。[v2rayN 的 VMess 分享格式](https://github.com/2dust/v2rayN/wiki/Description-of-VMess-share-link)未列出该扩展，第三方客户端可能忽略它。

### WireGuard 地址与密钥

Clash 和 Stash 的 WireGuard `mtu` 须为 68 至 65535，省略或填 0 时使用内核默认值。此范围不套用于 sing-box。

WireGuard 的私钥、每个对端的公钥和非空预共享密钥须使用标准 Base64，解码后各为 32 字节。密钥格式不符时会过滤节点并点名字段，严格模式返回 422。

WireGuard 的 `reserved` 可用三个字节的数组或对应的 Base64 字符串，空数组视为未设置。读取 `wg://` 和 `wireguard://` 链接时，也支持以逗号分隔的三个字节。输出分享链接时仍会过滤需要保留 `reserved` 的节点。

WireGuard 对端的 `allowed-ips` 会去掉首尾空白和空项，省略无效前缀并提示。`peers` 中显式指定却没有任何有效前缀时会跳过整个节点。Clash 和 Stash 还要求 `peers` 列表中的每个对端明确提供前缀，缺失时跳过整个节点。

Mihomo 扁平单对端允许省略顶层 `allowed-ips`。显式指定时，Clash 和 Stash 会写回有效前缀，并同时生成单项 `peers` 让内核应用该范围，无有效前缀时跳过节点。已有 `peers` 列表时以列表为准。分享链接无法保留该限制，会过滤节点。**转换到 sing-box 时，请在源配置的 `peers` 中指定前缀**。仅写顶层 `allowed-ips` 会触发告警，sing-box 产物仍沿用对端缺省时的 `0.0.0.0/0` 和 `::/0`。

WireGuard 本地地址按 IP 和前缀长度去重，省略无效地址和前缀，去掉本地 IPv6 的接口标识（zone）。这些省略和接口标识变更会在诊断中提示。Clash 和 Stash 仅保留首个 IPv4 和首个 IPv6 地址。sing-box 为未指定前缀长度的 IPv4 和 IPv6 地址分别补上 `/32` 和 `/128`。这三个目标在没有可用本地地址时都会跳过该节点。分享链接中的对端 IPv6 接口标识会保留并进行 URL 转义。

### Snell 与复用

Mihomo 的 Snell 缺省版本或 `version: 0` 表示 v1。转到 Clash 和 Stash 时继续省略版本，转到 Surge 4、Surge 6 和 Surfboard 时显式写入 `version=1`。转换器读取未写版本的 INI 时沿用 v4 并提示核对。Clash 和 Stash 支持 v1 至 v5，Surge 系目标会过滤负版本及高于 v6 的版本。Surfboard 的 v6 还要求 12 至 255 字节的 PSK 且未开启混淆。

[Loon](https://nsloon.app/docs/Node/) 3.5.4 起支持 Snell v4/v5，输入可用位置密码或 `psk=`。Loon 默认 v4，[Surge](https://manual.nssurge.com/policies/snell.html) 的 `[Proxy]` 策略默认 v1。两者使用相同的 INI 语法。为兼容既有订阅，转换器在省略 `version` 时统一按 v4 处理并提示核对。若原配置依赖 Surge 的默认值，请显式填写 `version=1`。

Surge 支持 Snell v1 至 v3 的 HTTP 和 TLS 混淆，v4 和 v5 仅支持 HTTP 混淆，v6 不支持混淆。导出到 Surge 4 和 Surge 6 时，若 v4/v5 使用 `obfs=tls` 或 v6 使用 `obfs=http`、`obfs=tls`，普通模式保留原字段并在转换与诊断中提示连接风险，严格模式返回 422 `node_incompatible`。

Clash 和 Stash 接受 Snell 的缺省版本与版本 1 至 5。缺省、v1 和 v2 仅支持 TCP。对这些版本显式启用 UDP 或使用不支持的版本时过滤并提示，严格模式返回 422 `node_incompatible`。Snell 的 INI `reuse` 键和值不区分大小写。启用连接复用时仅 sing-box 输出 `reuse: true`，其余目标跳过该节点。省略或关闭时维持原有行为。

sing-box 1.14+ 使用 v4 表示 Snell v4 和不含 QUIC 代理模式的 v5，v6 需要 12 至 255 字节的 PSK。Loon 的 Mieru 节点使用单个 TCP 端口，用户名和密码各为 1 至 64 字节。`udp=true` 允许通过 TCP 连接转发 UDP 数据报。

转换到 [Surfboard Snell](https://getsurfboard.com/docs/profile-format/proxy/external-proxy/snell) 时写明版本，并为 v3 及以上保留显式 `udp-relay`。v4 的 `tls` 混淆需要兼容的服务端，v5 仅保留 HTTP 混淆，v6 不支持混淆。Surge 和 Loon 输入中的 `underlying-proxy` 转到 Clash 和 sing-box 时会解析节点引用，无法保留中继链的目标会过滤依赖该链的节点。

### AnyTLS、Vision 与 TUIC

TUIC 分享链接保留 `congestion_control` 和 `udp_relay_mode`。[Surge 的 TUIC 参数表](https://manual.nssurge.com/policies/tuic.html)未列出这两项、零往返握手及心跳间隔。文本或 URI 目标无法保留的 TUIC 参数、MPTCP、SMux、TFO 和客户端指纹会在转换与诊断中点名提示，严格模式返回 422。[Surge](https://manual.nssurge.com/policies/parameters.html#tfo) 与 Surfboard 使用 `tfo`，[Loon](https://nsloon.app/docs/Node/) 和 [Quantumult X](https://raw.githubusercontent.com/crossutility/Quantumult-X/master/sample.conf) 使用 `fast-open`。Loon 只写入与其 `tls-profile` 取值一致的客户端指纹。导回 Loon 时保留版本化名称。转到 Clash、Stash 或支持通用指纹的分享链接时，`safari-ios18` 和 `safari-ios-26` 映射为 `safari`，`chrome147` 映射为 `chrome`。转到 sing-box 时保留同名的 `chrome`，省略不能精确对应的版本化指纹并提示。若同时启用 REALITY，因其必须使用 uTLS，会过滤无法保留指定指纹的节点。`default` 和 `global` 沿用客户端默认值。无法映射的配置会省略并提示，严格模式返回 422。

sing-box 按应用覆盖选项后的状态检查 AnyTLS 的 `tcp_fast_open`、REALITY 与 ECH 冲突、TUIC 的 `uuid`、`congestion_control`（`cubic`、`new_reno`、`bbr`）、`udp_relay_mode`（`native`、`quic`）。不兼容的节点会被过滤并说明字段，严格模式返回 422 `node_incompatible`。

sing-box 输出会保留 TUIC 的正时长（含亚毫秒值），裸整数按毫秒解释。无效或超出范围的心跳会导致该节点被过滤。sing-box 未命名的出站、端点和 DNS 服务器默认分别按所在数组的零基下标命名。出站和端点共用标签空间，转换时先保留显式标签，再分配数字标签。两个未命名项同号时出站优先，冲突项改用 `outbound-序号` 或 `endpoint-序号`，必要时再加数字后缀。重复的显式标签仍会导致关联的 detour 无法解析。[SOCKS](https://sing-box.sagernet.org/en/docs/configuration/outbound/socks/) 省略版本时使用 5，版本 4 和 4a 仅向 sing-box 输出。

Clash 原生往返时，AnyTLS 的 `idle-session-check-interval`、`idle-session-timeout`、`min-idle-session` 按 Mihomo 的整数解码规则校验。保留数值和可解析的整数字符串，包括 0、负数和带引号的整数。数值型小数在客户端按整数截断，字符串 `"1.5"`、`"30s"` 等无法解析，整条节点会被过滤并提示字段名。

[MetaCubeX 的 AnyTLS 文档](https://wiki.metacubex.one/config/proxies/anytls/) 使用整数秒表示 `idle-session-check-interval` 和 `idle-session-timeout`。[sing-box](https://sing-box.sagernet.org/en/docs/configuration/outbound/anytls/) 的 `idle_session_check_interval` 和 `idle_session_timeout` 为时长字符串，`min_idle_session` 与 `min-idle-session` 均为数量。sing-box 原生时长支持复合单位、`d` 和正负号，例如 `1d2h` 和 `-1s`。同格式保留原拼写和有符号的整数数量。若两个时长中有非字符串、`null` 或无法解析的值，或数量无法在 JSON 数字归一化后解码为整数，转换会过滤该节点。例如 `-1` 可用，`-9223372036854775808` 会被舍入到 64 位整数范围之外。跨格式只转换可等价表达的值。无法保留的空闲会话字段会省略并提示，严格模式返回 422 `node_incompatible`。[Stash 的 AnyTLS 说明](https://stash.wiki/proxy-protocols/proxy-types) 未列出这三项，因此不向 Stash 写入。

VLESS 的 `xtls-rprx-vision` 要求 TCP 和 TLS 或 REALITY，不能同时使用 WS、gRPC、XHTTP 等其他传输或启用 `smux` / `multiplex`。不兼容时过滤节点并在诊断中列出原因，转换器不会自动打开 TLS。选择 `security=reality` 时，公钥 `pbk` 须为 43 字符的无填充 Base64url，解码后为 32 字节。短标识 `sid` 可省略，填写时须为至多 16 位的偶数长度十六进制串。缺少公钥或字段格式错误时整条节点会被过滤，严格模式返回 422 `node_incompatible`。

### Hysteria 与 Hysteria2

Hysteria 与 Hysteria2 支持 `10 mbps` 和 `10.5 Mbps` 这样的带宽写法，`B` 表示字节，`b` 表示比特。非整数 Mbps 优先以精确的整数单位表示。sing-box Hysteria2 只接受整数 Mbps，精度无法保留时过滤节点并注明 `UpBandwidth/UpMbps` 或 `DownBandwidth/DownMbps`。sing-box 保留两个版本的 `server_ports` 和 `hop_interval`，以及 Hysteria2 的 `hop_interval_max` 与 Gecko 包长上下限。跳跃间隔上限为零时沿用固定间隔。上限为负数时，Clash 和 Stash 保留节点，省略整个 `hop-interval` 并提示，严格模式返回 422。Gecko 包长须为整数，零表示采用默认值。非法值会过滤节点，严格模式返回 422。启用端口跳跃时，sing-box 要求非零间隔至少 5 秒。Clash 的整数秒间隔和 Hysteria2 整数秒范围可往返转换，无法表达的小数秒会提示，严格模式返回 422。

sing-box Hysteria v1 的 `auth` 支持 Base64 字符串和 0 至 255 的整数字节数组。转换器不读取或转发 `tls.ech.config_path` 指向的本地文件。启用 ECH 保留时会过滤依赖该路径的节点。REALITY 与 `disable_sni: true` 冲突。普通出站和 WireGuard 端点均保留显式的 `tcp_fast_open` 和 `tcp_multi_path` 开关。Mihomo 的 `interface-name` 对应 `bind_interface`，TLS 节点的 `disable-sni` 对应 `disable_sni`。旧式 `domain_strategy` 在 sing-box 1.14.9 默认不可用，`routing_mark` 仅支持 Linux。跨平台输出省略 `ip-version`、`routing-mark` 等无法直接保留的选项并提示，严格模式返回 422。

分享链接要求 ASCII 主机名或有效的 IP 字面量，国际化域名请先转成 Punycode。VMess 和 VLESS 的 QUIC 分享链接需要 TLS 或 REALITY。Surge 及 Surfboard 的 WS Host 可以包含合法端口，不能含有额外请求头分隔符或空白。

[Hysteria v1](https://sing-box.sagernet.org/en/docs/configuration/outbound/hysteria/) 的结构化 `auth` 是 Base64 编码。sing-box 优先读取 `auth_str`，Mihomo 优先读取 `auth`。分享链接的 `auth` 参数按文本处理。非 UTF-8 内容仅向 sing-box 和 Clash 以编码形式输出。sing-box 的空白 `up` 和 `down` 不会覆盖 `up_mbps` 和 `down_mbps`。Hysteria v1 的 `faketcp` 和 `wechat-video` 可以转为 Clash、Stash 或支持该协议的分享链接，转为 sing-box 时会过滤。

sing-box 的 Hysteria2 `server_ports` 支持单个字符串或字符串数组，每项表示一个端口或一个范围，例如 `"443"` 或 `["443:443", "5000:6000"]`。未提供有效单端口且仅有合法跳端口配置时，转换会使用首个端口作为固定端口。

Hysteria2 的 `hop-interval` 按秒读取，`salamander-password` 或 `obfs-password` 用于混淆。仅有 `obfs-password` 而未指定 `obfs` 时，Clash、Stash 和支持 Hysteria2 的分享链接保留密码，sing-box 过滤该节点并提示 `obfs`。转换到 Surge 6、Surge 4、Surfboard 和 Loon 时会过滤携带 Hysteria2 混淆的节点。Surge 4 兼容格式会过滤所有 Hysteria2 节点。Surge 6 和 Loon 输出保留 ALPN 列表和整数 Mbps 下行带宽。Surfboard 输出仅保留首个 ALPN 值，省略其余值时会在诊断中提示。Surge 6、Surfboard 和 Loon 省略上行带宽设置时会在诊断中提示。

## 出站链的保留范围

- Clash 和 sing-box 支持节点名引用。Clash 与 Stash 的完整配置还可重建同一来源的静态 `dialer-proxy` 组。Stash 的节点名引用仍会被过滤。Stash 和 ClashR 仅以 Mihomo 作语法参照。纯节点列表不携带组。
- Mihomo 静态组可保留 `empty-fallback`、`disable-udp`、`expected-status`、`max-failed-times`、`hidden`、`icon` 等设置。`empty-fallback` 可指定一个内置出站或节点。列表不能用作兜底名称，单元素列表也不合法。空串或 `null` 的兜底名称按缺省处理。`timeout: 0` 视为未设置。选择器默认项不在有效成员中时使用首项，仅 `url-test` 读取 `tolerance`。布尔字段的整数按零为假、非零为真处理，不接受引号内的布尔字符串。`interval`、`timeout` 和 `max-failed-times` 保留有符号整数。浮点数向零截断，整数字符串按前缀解析，例如间隔 `'010'` 为 8 秒。`tolerance` 的数值按无符号 16 位转换，字符串需在 0 至 65535 之间。`expected-status` 的数值端点按 Mihomo 的规则解析为无符号 64 位整数再转为 16 位，输出保留原字面值。浮点 `expected-status` 无效。
- Mihomo 静态组可用的内置成员为 `DIRECT`、`REJECT`、`REJECT-DROP`、`PASS`、`PASS-RULE` 和 `COMPATIBLE`。兜底引用不存在、重名或被过滤时，诊断会点明 `empty-fallback`。仅含静态成员时，`filter` 不参与筛选，`exclude-filter` 按原名匹配，`exclude-type` 按 Mihomo 适配器名称（如 `Shadowsocks` 或 `Selector`）忽略大小写匹配，多个类型用 `|` 分隔。先移除被排除的成员，再解析依赖。全被排除时使用 `empty-fallback`，未指定时使用 `COMPATIBLE`。已排除的节点仍独立参与订阅转换，目标不支持它时仍有节点告警，严格模式返回 422。使用远程提供方或自动加入成员的组无法按固定列表重建。
- sing-box 的 `detour` 可引用同一来源的静态 `selector`、`urltest` 及嵌套组。转回 sing-box 时保留成员、默认选择、探测地址、周期、容差、空闲超时及是否中断现有连接。节点或组引用的 `block` 出站按独立标签保留，转 Clash 或 Stash 时映射为 `REJECT`。多个普通直连映射到同一个内置直连时，按首次出现的顺序保留一项，默认选择也随之更新。指定绑定接口、地址、连接超时、TCP/UDP 选项、`network_type`、`network_strategy` 或 `fallback_network_type` 的 `direct` 按独立出站保留。启用 `preserve` 时，`domain_resolver` 按来源匹配唯一且可独立重建的直连 DNS 服务器，重写标签并保留超时、策略、缓存和子网设置。重名、缺失、依赖代理或无法保留 DNS 时会提示无法重绑并过滤依赖节点。不会转发本地套接字路径或网络命名空间。
- `selector` 的 `default`、`urltest` 的 `url` 和 `tolerance`、两种组的 `interrupt_exist_connections` 为 `null` 时按缺省处理。把 `url` 或 `tolerance` 放在 `selector` 上，或把 `default` 放在 `urltest` 上，即使为 `null` 也会被拒绝。
- 直连的 `detour`、`bind_interface`、`domain_resolver` 为 `null` 或空串时按缺省处理。`override_address` 仅可为空，`override_port` 和 `proxy_protocol` 仅可为零或空值。两个绑定地址按合法 IP 检查。设置 `bind_interface`、`inet4_bind_address`、`inet6_bind_address` 中任一绑定，或启用 `tcp_fast_open` 时，显式指定 `network_strategy`（`default`、`hybrid` 或 `fallback`）都会冲突，和 `network_type`、`fallback_delay` 无关。未指定该策略时，若同时有上述绑定或快速打开、非空 `network_type` 和零备用延迟，还需要非空的 `fallback_network_type`。路由标记和解析器 TTL 不接受负零。迁移旧 `domain_strategy` 时，转为 `domain_resolver.strategy`，优先使用显式解析器的非默认策略。解析器对象中的可选策略、缓存、TTL、子网及未知字段为 `null` 时会省略，未知非空字段仍拒绝。直连拨号及解析器时长保留原有正负号。时长字段如 `connect_timeout`、`timeout`、`interval` 和 `idle_timeout` 不接受 `null`。转 Clash 或 Stash 时，中断现有连接或自定义空闲超时会触发过滤。
- 转 Clash 或 Stash 时，可表达的直连出站会写成 `proxies` 中的 `type: direct`，沿用或重命名标签，并同步更新节点、组成员和默认项。它不计入订阅节点数。绑定接口 `bind_interface`、`tcp_fast_open`、`tcp_multi_path`、`routing_mark` 分别映射为 `interface-name`、`tfo`、`mptcp`、`routing-mark`。`domain_strategy` 的双栈、优先和仅用 IPv4 或 IPv6 策略映射为 `ip-version`。将生成的 Clash 或 Stash 配置再次导入时，节点的 `dialer-proxy` 直接或经静态组引用、或由 DNS 单独引用的带选项 `direct` 仍按直连控制出站重建，保留上述五类选项、组默认项和引用关系。Mihomo 的 `ip-version` 不区分大小写，数值及未知字符串按内核默认的 `dual` 处理。数值接口名、节点名和 `dialer-proxy` 引用按内核的字符串解码方式转换。整数使用十进制，浮点数使用科学计数法，例如 `12.5` 引用 `"1.25E+01"`。保留前导零时请使用字符串。整数形式的 `tfo`、`mptcp` 以非零为真。有限数值型 `routing-mark` 向零截断，带引号的小数仍然无效。`.nan`、`.inf` 和 `-.inf` 作为接口名时分别转换为 `NaN`、`+Inf` 和 `-Inf`。作为路由标记时，Clash 和 Stash 保留 YAML 非有限数值，由内核在本机解码，转 sing-box 时拒绝该依赖以避免改变标记。原生目标保留有效的有符号整数标记，超出 32 位无符号范围时无法转为 sing-box，将报告依赖损失。配置校验通过不保证宿主机能实际应用路由标记。已知拨号参数的 `null` 按缺省处理。`interface-name`、`ip-version`、`dialer-proxy` 允许空字符串，`routing-mark`、`tfo`、`mptcp` 的空字符串会导致依赖节点被过滤，严格模式返回 422。若只剩缺省值，原生目标用 `ip-version: dual` 保留具名出站。Mihomo v1.19.32 的 `NewDirectWithOption` 固定支持 UDP，未把 `dialer-proxy` 交给拨号器。Clash 和 Stash 输出会保留该引用，校验依赖、循环和改名，不保证内核实际经由此上游拨号。转 sing-box 时不支持直连出站上的该选项，依赖节点将被点名过滤。没有选项或未被引用的独立 `direct` 仍按不支持的节点报告。含 `network_type`、`domain_resolver` 等无法等价转换的字段时，按字段名告警并过滤依赖节点，严格模式返回 422。Stash 产物仅用 Mihomo 作语法参照，尚未验证原生客户端对自定义直连的支持。
- 组名和成员按来源解析，重命名时同步更新引用。静态组的 `exclude-filter` 按原名判断，成员改名后会改写为匹配同一批成员的表达式。重名、断链、循环、成员被过滤、动态组或无法保留的选项都会点名说明依赖节点及原因。严格模式返回 422 `node_incompatible`。

## DNS 解析与分流

先查看来源的 `dns` 与 `hosts`，再检查目标能否保留解析器、出站组和策略。需要判断是否允许降级时，对同一份输入比较普通诊断与 `strict=1` 的结果。

### DNS 数量与展开限制

以下上限在转换和诊断时都生效。超限返回 HTTP 400 `config_invalid`，错误仅说明超限字段与阈值，不输出部分配置。

- sing-box 的 `dns.rules` 最多 4,096 条。规则中的 `domain`、`domain_suffix`、`domain_keyword` 数组按元素累计，合计最多 4,096 项。
- 每个来源及同一次请求的所有来源，展开后的普通策略与代理服务器策略合计最多 4,096 条。Mihomo 的 `nameserver-policy` 和 `proxy-server-nameserver-policy` 共用额度。逗号分隔的模式逐项计数，重复项也占用额度。选择 DNS 来源前先检查总数。
- 每份 DNS 配置的策略与解析器组合最多 16,384 个。每个组合累加模式、解析器主机、路径、查询串和出站标签的字节数，合计最多 8 MiB，防止同一长地址或整个解析器池随策略重复展开。
- 每个来源和合并结果中的 `hosts` 最多 20,000 条地址记录，同一域名的多个地址分别计数。每份 `fake-ip-filter` 最多 20,000 项。启用 fake-ip 时，域名模式下的集合名逐项计数，规则模式下的正则表达式不按逗号拆分。

### 多来源合并与解析器选择

多源转换支持将仅含 sing-box DNS 配置的 JSON 与节点源合并，未能保留的 DNS 规则仍会计入诊断。仅包含 WireGuard 端点的 sing-box 节点列表输出 `endpoints` 和空数组 `outbounds: []`。

合并多个订阅时，转换器独立汇总各来源的 `hosts`。同一键有不同值时，按订阅顺序保留首个值并提示冲突。DNS 解析器按来源顺序选择，单独的 `hosts` 不占用解析器的选择位置。

- 完整 DNS 指包含通用解析器或域名解析策略的配置，例如 Mihomo 的 `nameserver`、`fallback`、`nameserver-policy` 或 `proxy-server-nameserver-policy`。只选用一份解析器配置。
- 含 `direct-nameserver` 且无通用解析器和策略的来源按直连专用池处理，即使还含 `hosts`、`default-nameserver` 或 `proxy-server-nameserver`。后续首份完整配置可取代该池，启用 `preserve` 时会提示替换。
- 若先选中的来源仅有 `default-nameserver` 引导池或 `proxy-server-nameserver` 代理池（或两者都有），则沿用先到优先的顺序。遇到后续完整配置会在诊断中提醒。Clash 和 Stash 完整保留先选中的设置时，状态仍为 `preserved`，仅此选择不触发严格模式错误。

从 sing-box 转换到 Surge 6、Loon 和 Quantumult X 时，全局 DNS 使用 `final` 指定的解析器。省略 `final` 时使用首个解析器。若源中有多台服务器且选中的解析器能写入目标配置，诊断会说明全局解析器的选择。仅此选择可通过严格模式。选中的解析器无法写出时，诊断会提示替换原因。

多源合并时，若启用 `preserve`（默认开启），完整 DNS 配置取代直连专用池后，所有完整配置目标（包括 Clash 和 Stash）都会在 `inspect=1` 的 `warnings` 中提示这次替换。仅发生这种替换时，`dnsStatus` 为 `translated`，GET 和 HEAD 省略解析器池告警头，严格模式可通过。若已选中完整配置，后来的直连专用池不会触发替换告警，Clash 和 Stash 完整保留原生配置时仍显示 `preserved`。

启用 `preserve` 后，如果目标还需要改用默认解析器，例如 Surge 4 或 Surfboard 无法保留所选的 DoH 解析器，诊断会显示 `dns_resolver_replaced`，GET 和 HEAD 会返回 `dns_pool_approximated` 告警头，严格模式返回 422。

设为 `preserve=0` 时，所有完整配置目标都使用默认 DNS。以上述直连专用池与完整 DoH 配置合并为例，GET 和 HEAD 返回 200，无 `Warning` 头。诊断中的 `dnsStatus` 为 `default`，`warnings` 为空。严格模式下转换和诊断也都返回 200。

### DNS 开关、地址族与 fake-ip

Clash、Stash 和 ClashR 会根据 sing-box 的 `dns.strategy` 设置 `dns.ipv6`。`ipv4_only` 关闭 IPv6，`ipv6_only` 开启 IPv6。`prefer_ipv4` 与 `prefer_ipv6` 开启双栈并提示无法保留优先级。ClashR 会分别保留原有 `nameserver` 和 `fallback`。Surge 的普通 `dns-server` 与远程池并存时，Clash 会为代理域名解析池和直连分流规则中的这些解析器添加 `#DIRECT`。Clash、Stash 跳过无法表达的 `domain_keyword` 策略并提示。

未指定 `enhanced-mode` 或显式使用 `redir-host` 时，转 sing-box 和文本目标不会因 `fake-ip-filter` 中的空字符串或纯空白项告警。此时 `fake-ip-filter-mode`、`fake-ip-range` 和 `fake-ip-range6` 都不生效，单独设置这些字段也不会触发降级。Clash 和 Stash 会保留未启用的原始列表及选项。启用 `fake-ip` 后，原生目标仍会清理非法空项并告警，严格模式返回 422。

保留原生 Mihomo DNS 设置时，未指定 `enhanced-mode` 的 ClashR 配置沿用 `redir-host`，不注入默认的 fake-ip 地址段和过滤器。显式使用 `fake-ip` 时不区分大小写，保留地址段和过滤器。带区域标识的 IPv6 DNS 支持裸地址和方括号地址，指定端口时须加方括号。DNS URL 的区域分隔符只转义一次，如 `https://[fe80::1%25en0]:8443/dns-query`。sing-box 结构化 `server` 使用主机原文 `fe80::1%en0`，端口单独写入 `server_port`。若接口名为 `25en0`，则结构化地址为 `fe80::1%25en0`，URL 中为 `[fe80::1%2525en0]`。Mihomo 的 HTTP/3 DNS 使用 HTTPS 地址与 `#h3=true`。转换为 sing-box 时，所有来源的 DoH 地址（含 Surge、Loon、sing-box 旧式 `address` 以及 Mihomo 的各解析池和策略）均保留路径，省略 URL 查询串。sing-box 结构化 `path` 按字面路径处理。普通模式通过 `dns_pool_approximated` 提示，告警不含查询值，严格模式返回 422。

INI 的 `doh3-server=off` 视为未设置，不影响其他解析器。`doh3-server` 对 `https://` 和 `h3://` 地址都要求 HTTP/3。Clash 和 Stash 使用 `#h3=true`，sing-box 使用 `type: h3`，Surge 6 和 Loon 输出 `h3://`。ClashR 只能使用普通 HTTPS，会提示 HTTP/3 降级和 `dns_group_approximated`，严格模式返回 422 `dns_incompatible`。`doh-server` 的普通 HTTPS 地址继续使用 DoH。

Mihomo v1.19.32 缺省关闭 DNS。启用 `preserve` 时，如果源 DNS 块含有解析设置但未指定 `dns.enable`，Clash 和 sing-box 会沿用源设置并启用 DNS。转换和诊断都会提示这一变化，缺少该开关本身不会触发严格模式拒绝。

启用 `preserve` 且所选 Mihomo 源显式设置 `dns.enable: false` 时，sing-box 会使用目标默认解析器，跳过停用的解析池、fake-ip 和 DNS 分流策略。独立的顶层 `hosts` 仍按静态映射规则处理。转换和诊断会提示 `dns.enable`，诊断显示 `dns_resolver_replaced`，订阅带有 `dns_pool_approximated` 告警头。严格模式返回 422 `dns_incompatible`。纯节点列表不受影响。

当源 DNS 启用或未指定开关时，sing-box 将 Mihomo 的 `enhanced-mode: fake-ip` 映射到 `fakeip` DNS 服务器和地址查询规则，保留地址段、普通域名、`+.example`、`*.example` 和 `.example` 过滤项。不可表达的过滤条件或无效地址段会使整条 fake-ip 规则停用，并提示使用常规解析。文本目标无法完整保留 fake-ip 和地址族策略。上述无法保留的选项、未知的 `strategy` 和被跳过的策略都会产生诊断，严格模式返回 422 `dns_incompatible`。

保留源 DNS 时，Clash、Stash 的裸 IPv6 UDP 解析器附加 `#DIRECT` 等选项前会加方括号。sing-box 的加密 DNS 未显式指定出口时，私网、回环及链路本地地址在默认池、策略和最终服务器中均不自动经代理。

Clash、Stash 和 ClashR 输出会启用 DNS。转换 Mihomo DNS 配置时，源中缺少 `enable` 或显式关闭时会提示，没有可输出节点时，诊断仍报告源 `dns.enable` 缺失或关闭、`nameserver` 为空等情况，`dnsStatus` 为 `not_applicable`。此时不会提示已启用目标 DNS、补充解析池或省略 `prefer-h3`。`nameserver` 须为列表，标量按无效主池处理。显式空列表 `nameserver: []` 会被省略并提示，主解析器由客户端提供，直连、回退和分流专用池保持原有范围。Stash 还会省略 `prefer-h3`。源中填写了该字段时，只有明确关闭的值（`false`、`no`、`n`、`off`、`0`）免于提示，`1`、`maybe` 等含义不明的值也会触发提示。上述提示在没有其他降级时对应 `translated`，可通过严格模式。

Clash、Stash 和 ClashR 的 `fake-ip-filter`、`nameserver-policy` 和 `proxy-server-nameserver-policy` 只能引用产物实际包含的域名规则集。检查两个策略映射时，`+.example,rule-set:cn` 中的条目分别校验，缺少 `cn` 时保留 `+.example`。域名开头的混合键逐段独立解析，只有精确小写的 `rule-set:` 和 `geosite:` 会引用集合或站点，后续普通域名不继承前缀。`+.example,RULE-SET:missing` 的第二项是字面域名。清理无效项后若只剩特殊前缀，无法单独表示的混合大小写字面域名会被单独告警并省略，避免误绑定为集合引用。键首的集合前缀和域名模式下的 `fake-ip-filter` 前缀不区分大小写。键以 `rule-set:` 开头且含逗号时，Mihomo 只取前缀后到下一个冒号为止的部分，按逗号拆成集合名。例如 `rule-set:geosite-cn,rule-set:geosite-openai` 实际引用 `geosite-cn` 和 `rule-set`。没有逗号的策略键保留完整后缀。键首的 `geosite:` 遵循相同规则，组内带点的名称仍作为站点名。域名模式的 `fake-ip-filter` 对此类前缀始终取到下一个冒号。普通策略和代理专用策略转换到 sing-box 时也遵循上述分组和大小写规则。仅在启用 `fake-ip` 模式时检查 `fake-ip-filter`，普通模式的域名条目不按策略键规则拆分。使用 `redir-host` 或未指定模式时，Clash 和 Stash 保留未生效的列表，不因该列表告警或拒绝。源配置中的 `rule-providers` 不会整段复制。ClashR 不输出规则提供方，因此不能保留这些规则集引用。缺少对应集合或集合仅支持 IP 时，会移除该引用，保留同一列表中有效的集合并提示 `dns_policy_dropped`。严格模式返回 422，并标明集合名。

`geosite:` 的名称不能为空或仅含空白。校验时先去掉一个前导 `!`，再取第一个 `@` 之前的名称。因此 `geosite:!`、`geosite:@foo` 和 `geosite:!@cn` 都是空名。策略键、逗号列表、`fake-ip-filter` 和规则模式的 `GEOSITE` 行会剔除空名并告警，严格模式返回 422。域名开头的混合键只有小写 `geosite:` 表示站点引用。转换器不内置或下载 `GeoSite.dat`，非空名称按原文传递，未知站点可能被目标客户端拒绝，取决于客户端的数据文件。

`nameserver-policy` 和 `proxy-server-nameserver-policy` 按原文逐项校验。域名、模式值、规则集名和站点名首尾均不能有空白。空项、空模式（如 `+.`、`domain:`、`full:`、`keyword:`）、连续两个点、尾点和非法通配符均会被移除。`*` 必须独占一个标签，`+` 只能用在开头的 `+.` 中。匹配关键词请用 `keyword:bar`，`*bar*` 属于非法通配符。

例如 `a.com, b.com,c.com` 保留 `a.com` 和 `c.com`，`geosite:cn, private` 只保留 `cn`。无效项也占用 4,096 项的共享额度。保留源 DNS 时，普通转换保留目标可用的同级项并告警，诊断显示 `dns_policy_dropped`，严格模式下转换与诊断均返回 HTTP 422 `dns_incompatible`。ClashR 仍会省略不支持的策略，sing-box 的代理域名专用策略只支持域名、后缀和关键词。

原生 DNS 校验保留合法的同级过滤项。规则模式下的 `fake-ip-filter` 只允许域名相关规则和 `MATCH`，动作使用 `fake-ip` 或 `real-ip`。除 `MATCH` 外，移除两端的空格后规则内容必须非空。正则表达式内的逗号属于表达式，最后一段才是动作。规则格式或动作非法时，普通模式提示 `dns_policy_dropped`，严格模式返回 422 `dns_incompatible`。

### sing-box 默认出站与末尾规则

sing-box 的普通末尾 `MATCH` / `FINAL` 使用 `route.final`。拒绝规则与只含拒绝成员的策略组写成路由拒绝动作，混合组会移除拒绝选项并提示默认选项可能改变。主组仅表示拒绝时，未匹配的请求默认拒绝，不会自动放行。显式指定的出站必须可用于 DNS 拨号，无法保留时会报告 DNS 不兼容。

sing-box 1.14+ 转换用按顺序查询的方式翻译多解析器池，首个成功或域名不存在的响应即结束查询。诊断状态 `dns_pool_approximated` 表示源的并行和选择策略未完整保留。诊断状态 `dns_policy_dropped` 表示相关域名会沿用目标配置的其余 DNS 规则。

sing-box 源的 `hosts` 服务器中，`predefined` 里的有效 IP 映射会合并到静态 `hosts`，支持单个地址和地址数组。Clash 和 Stash 将多个地址写入顶层 `hosts`。ClashR 每个域名仅保留首个地址，省略其他不同地址时提示 `dns_hosts_dropped`，严格模式返回 422。sing-box 将精确域名转成 `predefined` 规则。无法写出的静态映射（例如 sing-box 目标的通配键）触发 `dns_hosts_dropped`。本地 hosts 文件不会随配置迁移。

显式 `final` 或缺省时的第一台服务器无法保留为全局解析器（包括只保留了静态答案的 `hosts`）时，其余查询改用可用解析器或目标默认设置，诊断提示 `dns_resolver_replaced`。同时丢失分流规则或静态映射时优先显示对应状态。未选中的 `dhcp`、`fakeip` 等无法保留时提示 `dns_pool_approximated`。解析器替换和池损失均带解析器池告警头，严格模式下与静态映射丢失一样返回 422。若 `final` 引用了源中不存在的标签，诊断单独提示引用无效。

sing-box 源中无需指定解析器的 DNS 动作（`reject`、`predefined`、`respond`、`route-options`）会被省略，诊断会提示动作名称。这些动作本身可通过严格模式，依赖这些动作的拦截、自定义响应或查询选项需要在目标配置中另行设置。[sing-box DNS 规则动作](https://sing-box.sagernet.org/configuration/dns/rule_action/)

Mihomo 的五个顶层解析器池都要求使用列表。策略值可用单个地址或列表，多个地址不能拼成逗号分隔的字符串。解析器地址中 `#` 后的节点名和组名可以包含空格。解析器池或策略键留空（YAML `null`）按缺省处理。列表内的 `null`、空字符串和纯空白条目均视为无效解析器。

启用保留时，显式配置的 `nameserver` 类型错误或全部解析失败，即使 `fallback` 可用也会返回 422 `dns_incompatible`。其他解析器损失在仍有可用的策略、静态映射或解析池时会产生告警，严格模式返回 422。文本客户端无法保留的 DNS 出站和地址选项也会触发告警及严格模式检查。Surge 的 `encrypted-dns-server = off` 表示禁用加密 DNS。

sing-box 按有效 `MATCH` 或 `FINAL` 选择 DNS 默认出站，显式指定的解析器出站优先。首组因过滤清空且未写兜底规则时，默认使用首个可用且不只拒绝的组。显式拒绝首组不会被改写。没有显式出站的 `localhost`、`.localhost`、`.local`、`.lan`、`.home.arpa` 解析器在各解析池、策略与最终选择中均默认直连，匹配完整标签，不区分大小写，忽略末尾的根域点。

当 sing-box 以 `MATCH,REJECT`、`FINAL,REJECT` 或纯拒绝组收尾时，流量仍按末条规则拒绝。只要前面存在有效的直连或代理分流，远程 DNS 优先使用能到达代理节点的主组，其次使用首个可用代理组或节点。全拒绝配置中的闲置节点不会启用 DNS。

没有可用 DNS 代理出站时，`preserve=1` 下依赖该出站的源远程解析器会使转换和诊断返回 422 `dns_incompatible`。指定 `#DIRECT` 的解析器仍可直连。使用默认 DNS 模板时，仅允许明确直连的域名、域名后缀和关键字规则通过引导解析器查询，保留排在前面的域名拒绝规则，其他查询默认拒绝。

sing-box 为代理域名逐出站或端点指定 `proxy-server-nameserver`，未设置专用池时复用主解析器。主池同时含直连和远程解析器时，代理域名只使用一个可直连的解析器，并提示解析池选择策略的变化。主池只有未指定出站的远程 DoH 时，为代理主机使用同地址的直连解析器以免循环。全局 `route.default_domain_resolver` 供直连和规则集下载使用，优先采用可安全复用的源主解析器，包括 Surge、Loon 和 sing-box 的主解析器。sing-box 指定 `dns.final` 时按该选择处理。Mihomo 主池中的 `#出站名` 若绑定到具体的直连控制出站，也可安全复用该解析器。若主解析器显式依赖代理且无法安全复用，无论是否另设代理专用池，全局默认均回退到引导解析器。引导解析器可能使用明文 DNS，普通模式提示 `dns_pool_approximated`，严格模式返回 422 `dns_incompatible`。代理专用池仅用于代理域名。直连拨号无法完整应用源 `nameserver-policy` 时提示 `dns_pool_approximated`，严格模式返回 422。域名、后缀或关键词策略只对匹配的代理主机名生效。`proxy-server-nameserver` 与 `proxy-server-nameserver-policy` 引用带选项的直连出站时，sing-box 会保留对应出站及改名后的绑定。专用 DoH 服务器自身的域名使用引导解析器。依赖代理的专用解析器可能形成循环，转换返回 422。单个代理域名只能指定一个解析器，多服务器池采用首个并提示。无法映射的专用策略会被省略并提示。严格模式拒绝这些降级。

### 解析器选项与域名策略

转换到 sing-box 1.14+ 时，Mihomo 的 `#ecs=` 仅应用于对应解析器的 DNS 查询规则。支持 IPv4、IPv6 地址和 CIDR。默认保留查询自带的 ECS，显式指定 `ecs-override=true` 时覆盖。多解析器回退时，每个解析器使用各自的设置。

Surge 6、Loon 和 Quantumult X 的转换会省略逐解析器的 ECS 参数，并在诊断中提示。无效的 ECS 参数也会触发提示。启用严格保留时，转换和诊断均返回 422 `dns_incompatible`。Surge 4 和 Surfboard 沿用解析器替换提示。

Quantumult X 的 `prefer-doh3` 对全部 DoH 地址生效，连接失败时可能回退到 HTTP/2。源解析器要求 HTTP/3（如 Mihomo 的 `#h3=true`）时，若可用的主解析器只有 DoH3，转换会保留这些地址并启用该选项。混合池优先沿用首个普通 DoH 或直连 UDP，两者并存时 DoH 会覆盖普通 UDP。诊断会提示省略的 DoH3 数量，包括 `default-nameserver` 和 `direct-nameserver` 中的 DoH3 地址。此类近似转换会提示 `dns_pool_approximated`，严格模式下转换和诊断均返回 422 `dns_incompatible`。

Clash 和 Stash 原样保留可用的 Mihomo `keyword:` 策略，诊断为 `preserved`。ClashR 可保留标准 `fallback-filter` 的 `geoip`、`geoip-code`、`ipcidr` 和 `domain`。ClashR 无法保留的筛选项、`prefer-h3` 或 Surge 直连和加密双池的选择语义会触发 `dns_pool_approximated`，严格模式返回 422。DNS 服务器为带单个尾点的 IP 时移除尾点，真实域名保留尾点。

Clash、Stash 和 ClashR 会把静态映射写入顶层 `hosts`。合并后若只剩静态映射，转换和诊断会提示解析器采用目标默认设置（`fake-ip`），状态为 `translated`，严格模式仍可通过。若另有 `enable: true` 等 DNS 设置，即使没有解析器，也会保留这些设置，不额外合成解析器或 `fake-ip` 配置。

Mihomo 的 `fallback-filter` 可以根据响应 IP 选择解析器。sing-box 目标沿用域名分流，无法等价保留这类响应判断。源提供 `fallback` 时，即使未写 `fallback-filter`，也按 Mihomo 默认的 `geoip: true` 和 `geoip-code: CN` 处理。诊断列出未保留的条件并提示 `dns_pool_approximated`，严格模式返回 422。

Clash 和 Stash 保留非空 `proxy-server-nameserver-policy` 时，需要配套的 `proxy-server-nameserver`。如果源配置缺少这个池，普通模式会优先复用源 `nameserver`。主池为空、启用了 `respect-rules` 或存在非直连 DNS 片段选项时，改用项目的引导解析器 `223.5.5.5` 和 `119.29.29.29`。补池时会提示 `dns_pool_approximated`，严格模式返回 422。已有的非空代理解析池保持原样。仅按过滤后仍有效的策略判断是否需要补池。空白策略和已全部移除的引用不会触发补池或补池提示。静态映射全部为空时省略顶层 `hosts`。

Clash 使用 `respect-rules`，Stash 使用 `follow-rule`。源配置任一开关为真时，目标输出只保留对应的开关并补齐代理解析池。两者的默认模板均包含 `nameserver-policy`。ClashR 不输出这两个开关。

### DNS 出站组与控制出站

Mihomo 解析器所用组中的内建成员保持源顺序。Clash 和 Stash 保留 `DIRECT` 与 `REJECT`，sing-box 分别映射到 `direct` 和专用的 `block` 出站。`REJECT-DROP` 转成 `block` 后无法保证静默丢包，`PASS` 等不能等价映射的成员也会提示降级，严格模式返回 422。此规则只针对 DNS 选择组，普通分流组的拒绝动作按原有策略处理。

Mihomo 静态选择组转 sing-box 时，`hidden: false`、`disable-udp: false`、空图标和默认的 `lazy: true` 不触发降级。未启用周期探测的手动组还会忽略不生效的探测参数。启用隐藏、禁用 UDP、设置非空图标或改变探测地址等无法保留的设置仍会告警，严格模式拒绝。

DNS 单独引用 Mihomo 的 `select` 组时，Clash 和 Stash 保留 `default-selected`、`empty-fallback`、`exclude-filter`、`exclude-type`、`disable-udp`、`hidden` 等设置。先按源名称和适配器类型执行排除，再同步改名后的默认成员与兜底成员。成员改名时，已执行的名称排除条件不会再次误删新名称。`include-all` 与 `include-all-proxies` 在本订阅内按名称排序展开，显式成员优先，同名成员仅保留第一次出现的位置，`filter` 只筛选展开的成员。可达的嵌套静态组逐层应用筛选和默认项。含选择设置的层级按子组在前的顺序重建，共享子组仅输出一次。只被筛掉的成员引用的直连出站不再单独输出，解析器或拨号链仍在使用的直连出站会保留。不下载额外提供方。依赖动态提供方或无法完整重建的组会提示 `dns_group_approximated`，严格模式返回 422。Mihomo v1.19.32 不使用组上的 `interface-name`、`routing-mark`、`tfo` 和 `mptcp` 拨号，原生转换保留这些字段。需指定拨号参数时，请配置在实际出站上。

### 近似转换与严格拒绝

默认模式下，以下转换会生成配置并在诊断中提示。勾选「严格保留 DNS 分流」后，转换和诊断都会拒绝对应的近似处理。

- Surge 6、Loon 和 Quantumult X 省略以主机名指定的 UDP 解析器，以及无法保留远程作用范围的 UDP 和 TCP 解析器。Loon 和 Quantumult X 还省略 TCP 和 DoT，Quantumult X 省略 DoQ。保留同池中可用的地址时提示 `dns_pool_approximated`，全部省略时改用目标默认 DNS 并提示 `dns_resolver_replaced`。两种情况都返回解析器池告警头。
- Surge 6、Surge 4、Surfboard、Loon 和 Quantumult X 会省略系统 DNS。Surge 4 和 Surfboard 使用目标默认 DNS，Quantumult X 仅保留首个普通 DoH 地址。保留部分解析器时提示 `dns_pool_approximated`，全部被替换时提示 `dns_resolver_replaced`。两种情况都返回解析器池告警头。
- YAML 或 INI 源 DNS 列表中部分服务器无法解析时，保留其余可用的解析器，省略因解析失败而变空的可选列表，并通过 `dns_pool_approximated` 提示。
- ClashR、sing-box、Surge 6、Surge 4、Surfboard、Loon 和 Quantumult X 会省略 Mihomo 的 `direct-nameserver`，并提示省略的直连专用解析器数量。直连域名会沿用目标配置的 DNS 设置。各来源都只有直连专用解析器时，Clash 和 Stash 保留首份直连配置，上述会省略该设置的目标在诊断中汇总省略数量。

#### 组、直连与拒绝的差异

- Clash、Stash 和 sing-box 将源 DNS 出站组替换为成员节点或目标策略组时，原组的选择状态可能丢失。文本目标也无法保留这类出站组。
- 完整保留名称、成员和选择行为的 sing-box `selector` 与 Clash `select` 等价。Mihomo 的 `url-test`、`fallback` 和 `load-balance` 组转 Clash 或 Stash 时保留原类型、健康检查设置及相应的容差或负载均衡策略。只有一个成员的原始自动组也保留。转 sing-box 时 `url-test` 组保留为 `urltest`，沿用测速 URL、间隔和容差。超出 sing-box 时长范围的间隔会回退并告警。未指定间隔时使用 300 秒。跨到 sing-box 时，无法表达的 `expected-status`、`max-failed-times`、`timeout`、`lazy`、`disable-udp`、`hidden`、`icon` 等有效选项会在告警中列出字段名，诊断为 `dns_group_approximated`，严格模式返回 422 `dns_incompatible`。源 DNS 组与生成的策略组重名时会改名重建，两个组的选择状态独立。此时以及自动测速组改成手动选择、成员删减或自定义选择行为丢失时会提示降级。
- 仅由 DNS 组引用的具名直连和阻断出站也参与绑定，不计入订阅节点或过滤数量。转换为 sing-box 时，若组中只有这类出站，默认解析可以使用源主解析器。若还包含依赖域名解析的代理，保留组成员，默认解析改用引导解析器并告警，严格模式返回 422。出站重名导致无法绑定时拒绝转换。
- DNS 出站组含根组最多 8 层。带选择设置的 Mihomo 嵌套组和使用默认探测参数的自动组在范围内保留组引用、成员顺序和默认项，重复成员保留首次出现的位置。父组按原组名和类型筛选单成员子组。其余需要展开的组按源顺序去重，找到多个可用节点时重建选择组，只有一个时使用该节点，范围内没有可用节点时回退到主组。展开导致选择语义变化时会提示降级。
- 转回 sing-box 时，DNS 服务器直接引用带选项的 `direct` 或 `block` 会保留独立出站，哪怕没有订阅节点引用它。引用只在 DNS 来源内解析。出站改名后会同步更新 DNS 与节点的 `detour`。主解析器通过这两类出站使用域名传输时，只有传输服务器自身的域名使用引导解析器，全局默认仍指向源主解析器。真正依赖代理的主解析器仍会触发防循环告警。无法安全重建的引用返回 422 `dns_incompatible`。
- 转 Clash 或 Stash 时，DNS 直接引用的带选项 `direct` 按上述直连选项映射，DNS 服务器片段与节点复用同一出站名。`block` 映射为 `#REJECT`。若直连约束无法等价表达，普通模式会点明原因并改用 `#REJECT` 阻止查询绕过约束，严格模式返回 422 `dns_incompatible`。缺失或重名的引用仍拒绝转换。再次导入 Stash 时，节点上的字面 `dialer-proxy: REJECT` 仍按不支持的引用过滤并告警，DNS 的 `#REJECT` 保留。
- Mihomo v1.19.32 的 `dns/util.go` 直接调用 `newSystemClient()`，系统解析器不会使用出站片段。没有指定出站或使用默认直连的 sing-box `local` 输出为裸 `system`，不再生成 `system://#DIRECT`。Mihomo 原生配置中已有的系统解析片段按字面意图保留引用，不代表 Mihomo 会按该引用拨号。若 sing-box 的 `local` 解析器依赖代理节点、选择组、测速组、带选项的直连或阻断出站，转 Clash 或 Stash 时会告警并改用 `rcode://refused`，避免向系统 DNS 发出不受约束的查询。严格模式返回 422。Clash 和 Stash 再导入时原样保留此拒绝响应。
- Clash 和 Stash 在上游列表及解析策略中保留 `rcode://` 的六种响应 `success`、`format_error`、`server_failure`、`name_error`、`not_implemented`、`refused`。`rcode` 协议名不区分大小写，响应码须使用小写。路径、查询串和片段不参与拨号，输出统一为 `rcode://响应码`。引导解析池 `default-nameserver` 仍要求可用的引导地址，不能使用 `rcode`。非法响应会被移除并告警，严格模式拒绝。若启用 DNS 保留，其他无法表达这些响应的完整配置目标返回 422，避免改成实际查询。仅节点和纯 URI 输出不渲染这类 DNS 配置。
- sing-box 源 DNS 的普通 `selector` 只有一个无额外参数的 `direct` 出站时使用默认直连。没有附加选择设置的 `selector` 仅指向一个带选项的 `direct` 或 `block` 时，解析器直接绑定对应出站。DNS 单独引用的 `urltest` 和显式配置默认成员或连接中断行为的 `selector` 仍保留组。转回 sing-box 保留 `default`、`url`、`interval`、`tolerance`、`idle_timeout` 和 `interrupt_exist_connections`。转 Clash 或 Stash 时分别映射为 `default-selected` 和 `url-test`，整秒周期按秒输出，缺省周期和容差分别按 180 秒和 50 毫秒处理。非默认空闲超时、非整秒周期或启用的连接中断无法等价表达，普通模式告警，严格模式返回 422。多成员组保留可用的直连和阻断成员，节点与 DNS 共用的选择组沿用同一绑定。若转换会丢失自动测速或自定义选择行为，则提示降级。含真实代理的主解析器仍执行防循环检查。
- 从 sing-box 转入时，带选项的直连控制出站会先改为不含 `&` 或 `=` 的安全名称，再绑定 DNS。对于无法改名的来源，Clash 和 Stash 会省略含 `&` 或 `=` 的 DNS 出站名称，保留同一地址上的 `h3=true`、`ecs=…` 等选项。内置选项优先于同名节点或组。
- ClashR 默认直连解析器，单独的 `#DIRECT`（忽略大小写）可无损省略。省略 `#RULES`、出站名称或其他片段参数，以及将 HTTP/3 改为普通 HTTPS 时仍会提示降级。

#### 域名与解析器范围的差异

- sing-box 会提示省略无效的 ECS、引导解析器和专用解析器等无法保持原作用范围的 ECS，以及其他无法映射的解析器选项。
- sing-box 会省略无法表达的通配 `hosts` 映射，按顺序处理主解析器池或同一分流策略中的多个不同解析器。两类池发生近似处理时都提示 `dns_pool_approximated`，严格模式下转换和诊断均返回 422 `dns_incompatible`。`geosite` 和 `rule-set` 策略可引用已编译的对应规则集，缺少匹配规则集或解析器的策略会被省略。
- 读取 sing-box 源时，无法映射的 DNS 分流规则（如使用 `domain_regex` 或指向未知解析器的规则）会被省略。源缺少可用解析器时，普通模式仍生成目标默认 DNS 配置。ClashR 会省略 `nameserver-policy`。这些分流策略丢失时提示 `dns_policy_dropped`。
- Surge、Loon、Quantumult X 和 Surfboard 会省略无法表达的 DNS 分流策略及静态 `hosts`。Surge 4、Surfboard 还可能改用目标默认解析器。这些文本目标会提示省略代理服务器域名专用的解析器或策略。若 Mihomo 的直连解析池和代理主机名解析池均仅使用同一个系统解析器，且没有代理主机名专用策略，sing-box 会复用该系统解析器解析代理主机名。

### 响应头中的 DNS 告警

直接转换和托管订阅的实时配置在 GET 与 HEAD 响应中使用以下 `Warning` 头。两种告警可以同时出现，同一标签只返回一次。可在原始 `/sub` 查询中添加 `inspect=1` 查看具体原因。

- `Warning: 299 subweb "dns_group_approximated"` 表示 DNS 出站组、出站标记或 ECS 等解析器参数未能完整保留。
- `Warning: 299 subweb "dns_pool_approximated"` 表示转换所选 DNS 配置时省略了无法解析的地址、目标无法表达的解析器或直连专用解析器，或采用了 sing-box 顺序查询、Quantumult X 的 DoH3 近似处理。

## 分流规则

社区 `.ini` 支持 `select`、`url-test`、`fallback` 和 `load-balance` 策略组、字面规则、HTTPS 经典规则列表与 Clash `domain`、`ipcidr`、`classical` 文本规则集。规则中的 `MATCH` 或 `FINAL` 必须放在最后。配置最多展开 60,000 条规则。远程规则集最多声明 1,024 次，最多引用 96 个不同的 URL，下载合计最多 32 MiB。GEOIP 标识符限 1 至 64 个英文字母、数字或连字符，首字符不能为连字符。策略组最多 1,024 个，展开后最多引用 500,000 个成员，成员名称合计最多 32 MiB。同组重复选择器去重，跨组复用同一模式的匹配结果（包括空结果）。组匹配超时返回 400 `config_invalid`。计数上限仍按组内去重后累加，所有组累计最多 16,384 个正则模式、4,000,000 次模式与节点的匹配。超限、无效规则、无法等价转换的 Clash 域名通配符或尚未支持的分组选择器会返回 `config_invalid`。ACL4SSR 等预设中的 `URL-REGEX` 会在诊断中提示并跳过，其余规则继续转换。

远程规则集每份最多下载 4 MiB，单份最多 60,000 项，一次编译累计最多 120,000 项。按去重前的条目计数，包括 Clash `payload` 中的空项。相同 URL 与类型供多个策略组复用时只计一次。按行读取的经典列表忽略空行与注释。解码后单份内容最多 4 MiB，累计最多 32 MiB，YAML 引用按展开后的标量长度计。超限返回 HTTP 400 `config_invalid`。128 KiB 及以上的 Clash YAML 与订阅 YAML 共用单槽解析队列，排队时间计入转换超时。

Clash YAML 规则集的根映射和所有嵌套映射都遵循[订阅解析限制](#订阅解析限制)中的键规则。重复的 `payload`、元数据中的重复键或不支持的复杂键都会使本次转换或诊断返回 HTTP 400 `config_invalid`。

自定义分流组的字面成员可引用最终名称或源名称，支持 `DIRECT`、`REJECT`、`REJECT-DROP`、`REJECT-TINYGIF`、`PASS` 和 `COMPATIBLE`。这里不接受 `PASS-RULE` 作为内置成员，普通非 provider 模式下引用它会返回 400 `config_invalid`。同一来源或多个来源中同名的节点在改名、添加旗帜或类型后，按出现次序将所有匹配的输出节点加入组。成员被过滤或改名时会提示，严格模式返回 422 `config_invalid`。引用不存在的成员仍为 400。`PASS` 和 `COMPATIBLE` 在 Clash、Stash 中原样保留，ClashR 映射为 `DIRECT`，其他目标省略这两个成员。发生映射或省略时会说明组名及成员，严格模式拒绝。

Mihomo、Stash 和 ClashR 完整配置只输出上述四种策略组。自定义分流配置中的 `relay` 或未知类型会返回 400 `config_invalid`。直接调用渲染器时，未指定类型按 `select` 处理，不受支持的类型会在空组处理前返回错误。

只有拒绝成员且受空组影响的父组也会改为拒绝，诊断会按各组列出直接受影响的规则数。混合组若仍有可用成员，继续保留。完整配置中的非 provider 组若没有可用成员（含节点被目标过滤），转换会将该组及指向它的规则改为拒绝，并在警告中给出组名和受影响规则数。严格模式返回 422 `config_invalid`。显式保留 `DIRECT` 的组仍可直连。`mixed`、`shadowrocket`、`v2rayn`、`v2rayng` 和 `quan` 选用自定义 `config` 时，转换和诊断均会校验分流配置及引用的远程规则，即使传入 `list=true` 也会触发额外请求。配置下载或校验失败会中止转换。空组同样按名称报告，分享链接本身不包含规则。目标过滤掉全部节点时仍检查所选自定义配置，转换错误摘要最多列出前 8 个空组（每个最多 96 个字符），诊断列出影响的规则数。

自定义组名与 `DIRECT`、`REJECT`、`REJECT-DROP`、`REJECT-TINYGIF`、`BLOCK`、`PASS`、`PASS-RULE`、`COMPATIBLE` 或 `GLOBAL` 重名时返回 400 `config_invalid`，比较时忽略大小写。规则负载不允许 Unicode 行分隔符。Surge、Surfboard、Loon 和 Quantumult X 的非正则规则若含 `#`、`;` 或 `//` 等可能改变行内含义的字符，返回 422 `rule_incompatible`。sing-box 同名规则集指向不同 URL 时也返回该错误。

[Surge](https://kb.nssurge.com/surge-knowledge-base/technotes/reject) 保留 `REJECT-DROP` 与 `REJECT-TINYGIF`。[Loon](https://nsloon.app/docs/Policy/) 保留静默丢弃，把后者映射到同样返回 1×1 GIF 的 `REJECT-IMG` 并提示。[Surfboard](https://getsurfboard.com/docs/profile-format/proxy/built-in-proxy/reject/) 接受 `REJECT-TINYGIF`，客户端按 `REJECT` 处理。Surfboard 的 `REJECT-DROP` 和 Quantumult X 的这两种策略均按普通拒绝输出。发生降级时，诊断列出规则序号、类型或策略组。严格模式返回 422 `rule_incompatible`，提示拒绝策略名及对应规则序号，或说明该策略来自策略组。

根据 [Mihomo v1.19.32 的 LAN 判定](https://github.com/MetaCubeX/mihomo/blob/v1.19.32/rules/common/geoip.go#L154-L160)，文本目标展开 `GEOIP,LAN` 或 `GEOIP,PRIVATE` 时在原 IPv4 列表上增加 IPv6 私网 `fc00::/7`、链路本地 `fe80::/10` 和回环 `::1/128`。[Quantumult X](https://github.com/crossutility/Quantumult-X/blob/master/sample.conf) 使用 `ip6-cidr`，其他文本目标使用 `IP-CIDR6`。静态展开未覆盖内核对未指定地址、多播等特殊地址的全部判断。

Clash 和 Stash 将扩展名为 `.list` 或 `.txt` 的远程规则集标记为 `format: text`，仅为已写出的规则集生成 `RULE-SET` 引用。

## 短链

工作台向 `APP_DOMAIN` 的 `POST /short-api/links` 发送 JSON。请求须带允许的 `Origin` 和 `Content-Type: application/json`，正文最多 16 KiB。`url` 是完整转换地址，`alias` 可选，启用 Turnstile 时再提供 `turnstileToken`。成功返回 201 和 `code`、`shortUrl`、`expiresAt`。跳转请求使用短链域名。

**短链是持有即可访问的凭证。** 跳转目标可能包含完整订阅地址，请勿公开分享或写入日志。新随机短码使用 22 位大小写字母及数字，旧短码仍可用。自定义别名由创建者选择，简短或常用词容易被猜到。关闭 Turnstile 后无需通过人机验证即可请求创建，其他用户可能耗尽共享额度或占满存储容量。

创建短链和托管链接时，存储不可用返回 503 `store_unavailable`。短链容量已满仍返回 503 `short_capacity`，别名冲突和托管配额用尽分别返回 409 `alias_unavailable` 和 409 `quota_exceeded`。

短链解析仅允许带主机名的 HTTP(S) 目标，包括从旧版本导入的记录。无法解析或含控制字符的目标返回 404，正常跳转返回无正文的 302。新建短链的目标不能含片段或尾部 `#`，旧记录仍按原规则解析。创建时按浏览器规则编码查询串中的空格、单引号和非 ASCII 等字符，已转义的百分号序列保持原样。页面和服务端均按 Go 序列化后的完整目标 URL 计算 8192 字节上限，例如路径中的 `|` 转为 `%7C`，占 3 字节。路径按字节处理百分号转义，`%FF` 和 `%C3%28` 可以保留，`%zz` 等无效转义仍会被拒绝。

## 托管订阅

管理接口位于工作台域名，要求允许的 `Origin` 和 JSON 正文。订阅客户端使用 API 域名下的 `/managed/{token}`。请分开保管站点管理令牌、记录所有者令牌和客户端订阅地址。

| 方法与路径 | 需要提供的内容 | 结果 |
| --- | --- | --- |
| `POST /managed-api/links` | `Authorization: Bearer …` 携带站点管理令牌，正文传 `query` 和可选的 `keepSnapshot` | 创建成功返回 201，立即保存 `ownerToken`、`url` 和 `expiresAt` |
| `POST /managed-api/links/status` | `ownerToken` | 查看当前链接、有效期、刷新和快照状态 |
| `POST /managed-api/links/rotate` | `ownerToken`，可选新 `query` | 更换访问地址，保留所有者令牌 |
| `DELETE /managed-api/links` | `ownerToken` | 撤销成功返回 204 |

`query` 是转换 URL 中问号后面的查询串。创建或提交新查询时会校验并尝试转换，首次 GET 可复用短暂缓存的结果。缓存最多保留 1 分钟、64 项、合计 8 MiB，仅在当前进程内使用。

每个数据库最多保留 256 条有效托管订阅。新建链接有效期为 90 天，刷新订阅不会续期。轮换会立即使旧链接失效，新链接从轮换时起重新计算 90 天。管理面板显示本地到期日期和剩余天数，剩余 14 天内会提示续期。

站点和托管链接均开启快照时，成功刷新会保存不超过 512 KiB（524288 字节）的正文及对应响应头。结果超限仍可实时交付，保留上一份合规快照。状态接口的 `snapshotAvailable` 表示当前可回退，`snapshotTooLarge` 表示最近一次成功结果超限。首次刷新即超限且无旧快照时，上游失败会直接返回错误。轮换时更改查询会清除旧快照。

新建托管订阅和轮换时提交的新查询字符串，严格按 `CONVERSION_MAX_REQUEST_BYTES` 限制，低于 16 KiB 的配置也生效。托管 JSON 正文最多为 `16 KiB + 6 × 该查询串上限`，默认 112 KiB。[反向代理模板](deployment.md#反向代理与端口)默认限制请求体为 128 KiB，提高查询上限时请同步调整请求体上限、请求体内存缓冲和请求行缓冲。已有托管订阅继续使用保存的查询。

严格模式适用于直接转换。托管面板识别 `strict=1` 和大小写不限的 `strict=true`，在发送创建请求前提示关闭严格模式。新建托管订阅和轮换时提交的新查询包含 `strict=1` 或 `strict=true` 会返回 HTTP 400，错误码为 `strict_not_supported_for_managed`。历史托管链接中的严格模式在刷新时降为默认模式。仅当 GET 或 HEAD 成功返回实时订阅或旧快照时，响应才包含 `X-Subweb-Strict-Downgraded: 1`。使用旧快照时还会返回 `X-Subweb-Snapshot: stale` 和 `Warning: 110 subweb "Response is stale"`。

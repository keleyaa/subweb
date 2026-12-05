# Docker 集成验证

```sh
npm run verify:integration
```

入口委托 [`scripts/verify-unified-stack.sh`](../../scripts/verify-unified-stack.sh)。它构建 Gateway，以锁定的外部镜像在随机命名的本地 Compose 项目中运行两种模式，结束后清理测试容器、测试卷和临时文件。**不会验证现有生产部署。**

| 范围 | 自动验证内容 |
| --- | --- |
| 短链启用 | Gateway、SubConverter、Linkvirel、Redis；APP 首页、API 健康检查和未知路径；创建、SHORT 跳转、Gateway 重启后解析、TTL 过期；Gateway 日志不含样例密钥 |
| 短链关闭 | 只运行 Gateway 和 SubConverter；短链路由禁用；合成节点经真实 Gateway 转为 Mihomo、Surge 6、Sing-box、Shadowrocket；使用 Surge 返回的受管 URL 再次拉取，并检查 Hysteria 2 节点 |

私网 URL 策略、响应大小、超时、并发、限流和请求头清理，由 Go 测试在可控依赖下验证，见 [转换测试](../../services/gateway/internal/conversion/service_test.go) 和 [HTTP API 测试](../../services/gateway/internal/httpapi/server_test.go)。Docker smoke 不使用真实 Cloudflare 凭据，不能替代部署后真实 Turnstile 挑战、TLS、DNS，以及 [客户端导入验收](interface.md)。短链灾备验证见 [运维](../operations.md)。

需要 Docker Engine、Compose v2、Node.js 24+、curl、OpenSSL 和可用的镜像来源。故障排查时保留终端显示的失败阶段，不要运行旧版部署流程替代此验证。

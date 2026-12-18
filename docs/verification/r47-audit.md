# R47 v1.0.0 审计修复验收

2026-12-18 在 `main` 的 `0b30fdc` 加本轮改动上完成附录 B。本地环境为 macOS arm64、Go 1.27.5、Node.js 24.14.1、npm 11.21.0、Docker Desktop Linux 引擎 29.10.2、Compose 5.8.1。使用合成订阅和临时目录，未修改现有 `.env`，未发布或操作生产服务。

**升级前检查**　`TRUSTED_PROXY_CIDR` 只接受空值或实际反向代理的单地址，IPv4 用 `/32`，IPv6 用 `/128`。宽网段会使配置校验失败，留空会忽略转发头。若提高查询串上限，须同步调整 Nginx 请求行缓冲和请求体上限，后者至少为 `16 KiB + 6 × 查询串上限`。详见[升级与回退](../operations.md#升级与回退)和[部署检查表](../deployment.md#反向代理与端口)。

## 全量检查

以下命令均从仓库根目录执行并通过。

```bash
go vet ./...
go test -race -count=1 ./...
go test -count=1 ./...
npm run typecheck && npm test && npm run build
node scripts/browser-gate.mjs --self-test
node scripts/browser-gate.mjs
bash scripts/verify-deployment.sh --check-unit-paths deploy/systemd
bash scripts/verify-deployment.sh --check-listener < deploy/nginx/subweb.conf
bash scripts/verify-deployment-selftest.sh --static
bash scripts/verify-deployment.sh
bash scripts/verify-deployment-selftest.sh
```

- Go 有测试的 18 个包全部通过。前端 17 个文件、391 个用例通过。Vite 提示运行时脚本 `/conf/config.js` 未打入模块包，构建成功。
- Chrome 159.0.8154.108 验证了 Vue 加载、非 443 源、canonical、Open Graph、CSP、Host 尾点、CORS 诊断、同源创建短链与 302 跳转，以及拒绝双尾点 Host 和错误 Origin。
- Compose、systemd 单元路径和 Nginx 1.29.4 模板通过。macOS 上通过临时命令包装器将门禁生成的单元目录按原路径只读挂载到断网 Linux 容器，执行 `systemd-analyze verify` 259.9。未启动宿主机服务或定时器。
- 隔离 Nginx 使用关闭的上游端口。已知主机收到 502，未知主机断开且新增 444 日志。托管 POST 的 112 KiB 和 128 KiB 请求到达上游，128 KiB 加 1 字节由 Nginx 返回 413，新增日志显示 `upstream_status=-`。自测覆盖 8443 端口的 IPv4 和 IPv6，也验证恢复旧的 8 MiB 上限会被门禁拦下。

## 资源上限

在六个独立的 Linux arm64 容器内运行当前源码编译的测试。每个容器限制 1 CPU、1 GiB 内存、禁用额外 swap、256 PID、UID 65532、只读根目录、断网，设置 `GOMAXPROCS=4`。表中峰值为 cgroup v2 的 `memory.peak`，包含测试进程和夹具，耗时取 Go 测试输出。全部容器的 `memory.max` 为 1,073,741,824 字节，`oom` 和 `oom_kill` 均为 0，退出码均为 0，`OOMKilled=false`。

| 输入 | 结果 | 内存峰值 | 耗时 |
| --- | --- | ---: | ---: |
| sing-box 700,000 个域名，4,193,806 字节 | 转换和诊断均拒绝 | 58.4 MiB | 0.06 秒 |
| Mihomo 单键 200,000 个模式，3,089,071 字节 | 转换和诊断均拒绝 | 50.6 MiB | 0.10 秒 |
| 4 路并发，每路 2 份流式 YAML 列表，每份 4,194,303 字节、1,048,573 项 | 全部拒绝 | 60.1 MiB | 0.01 秒 |
| 4 路并发，每路 2 份块式 YAML 列表，每份 4,194,297 字节、524,286 项 | 全部拒绝 | 56.5 MiB | 0.01 秒 |
| 4 路并发，每路 3 份合法社区规则集 | 每路输出 59,999 条域名规则及 MATCH | 101.6 MiB | 0.28 秒 |
| YAML 别名展开累计字节边界 | 32 MiB 成功，多 1 字节拒绝 | 22.2 MiB | 0.05 秒 |

超限返回 HTTP 400 `config_invalid`，不发送部分产物。两组 DNS 用例对每次转换和诊断分别断言 Go 累计分配不超过 64 MiB。两组并发超限规则集用例对四路合计执行同样的断言。按下方脚本独立复跑六组用例也都通过，四组超限用例中最高的容器峰值为 60.2 MiB。

另外用临时 Go 测试在相同限制下并发处理大份 DNS 输入。每组在同一个引擎上先并发执行 4 次转换，再并发执行 4 次诊断。sing-box 和 Mihomo 两组共 16 次请求均按预期拒绝。两组容器峰值分别为 116.6 MiB 和 107.8 MiB，均未触发 OOM。累计分配和容器峰值是不同指标，实测值仅适用于对应合成负载。

[DNS 限制](../configuration.md#dns-数量与展开限制)按普通与代理策略合计 4,096 条执行，另限制策略与解析器的组合数为 16,384 个，展开字段为 8 MiB。单份远程规则集最多 60,000 项，编译合计最多 120,000 项。解码字节上限分别为 4 MiB 和 32 MiB。前端复用已登记的 `config_invalid`，`TestServerErrorCodesR33` 校验错误码清单，`TestR47ConfigLimitsHTTP` 校验 HTTP 状态、消息长度和敏感值过滤。

### 复验内存用例

在已缓存 Go 依赖和门禁 Nginx 镜像的主机上，从仓库根目录用 Bash 执行。镜像仅提供 shell 和文件系统，测试二进制来自当前源码。

```bash
(
set -euo pipefail
work=$(mktemp -d "${TMPDIR:-/tmp}/subweb-r47.XXXXXXXX")
trap 'rm -f "$work/engine.test" "$work/ruleset.test" && rmdir "$work"' EXIT
image=nginx@sha256:4870c12cd2ca986de501a804b4f506ad3875a0b1874940ba0a2c7f763f1855b2
export CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOHOSTARCH)" GOPROXY=off
go test -c -o "$work/engine.test" ./internal/engine
go test -c -o "$work/ruleset.test" ./internal/engine/ruleset
chmod 755 "$work/engine.test" "$work/ruleset.test"
run_case() {
  docker run --rm --pull never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges --memory 1g --memory-swap 1g --cpus 1 \
    --user 65532:65532 --pids-limit 256 --no-healthcheck -e GOMAXPROCS=4 \
    --mount "type=bind,src=$work/$1.test,dst=/check.test,readonly" \
    --entrypoint /bin/sh "$image" -ec '
      cd /sys/fs/cgroup
      test "$(cat memory.max)" = 1073741824
      result=$(/check.test -test.v -test.run "$1" -test.timeout 120s -test.count=1)
      echo "$result"
      echo "$result" | grep -q "^--- PASS: TestR47"
      echo "memory.peak=$(cat memory.peak)"
      cat memory.events
      grep -qx "oom 0" memory.events && grep -qx "oom_kill 0" memory.events
    ' sh "$2"
}
run_case engine '^TestR47DNSLargeInputs$/^sing-box$'
run_case engine '^TestR47DNSLargeInputs$/^mihomo$'
run_case ruleset '^TestR47ClashLargeConcurrent$/^flow$'
run_case ruleset '^TestR47ClashLargeConcurrent$/^block$'
run_case ruleset '^TestR47ValidCommunityLists$'
run_case ruleset '^TestR47CombinedDecodedBytes$'
)
```

## 引擎长稳

执行 `bash scripts/soak-engine.sh . subweb:verify-dm10lrkk-0b30fdc`。本地镜像只提供根文件系统，入口为当前源码离线编译的 Linux arm64 测试程序。容器断网，限制 1 CPU、1 GiB 内存、256 PID，使用 UID 65532。

4 个工作协程各先完成一次 60,000 条规则的转换，随后循环转换小规则集。300 秒内共完成 1,456,503 次转换，含 4 次大规则集转换，退出码 0，`OOMKilled=false`。27 次 `docker stats` 采样中最大值为 53.51 MiB，采样无法确定瞬时峰值。该测试覆盖引擎，未测生产 HTTP 吞吐。

## DNS 语义复验

- `+.example,RULE-SET:missing` 保留 `domain_suffix:example` 和字面域名 `domain:RULE-SET:missing`，没有 `dns_policy_dropped`。普通策略转 sing-box 时，直连拨号解析池仍有独立的 `dns_pool_approximated`，严格模式按既有约定返回 422 `dns_incompatible`。仅代理专用池的混合字面域名用例通过严格模式。
- `rule-set:geosite-cn,rule-set:geosite-openai` 解析为 `geosite-cn` 和 `rule-set`。开启规则集模式时保留前者，后者缺失时省略并告警，DNS 策略不包含 `geosite-openai`。
- 另外用临时 Go 测试导出 10 种键形态 × 2 个映射 × 2 种规则集模式 × 3 个目标，另加两份 4,096 条策略的边界配置。断网执行 sing-box 1.14.9 的 `check -c` 通过 42 份，Mihomo 1.19.32 的 `-t` 通过 Clash 和 Stash 各 40 份，共 122 份。Stash 仅使用 Mihomo 检查语法，未连接真实节点。

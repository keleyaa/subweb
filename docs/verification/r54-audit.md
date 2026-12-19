# R54 修复与验收记录

本轮基于 `main` 的 `63f6c7f`，在 `codex/r54-audit-fixes` 按 P0-1、P2-1、P2-2 顺序实施。

## 修复映射

| 项目 | 实现与验证 |
| --- | --- |
| P0-1 | 整块输入仅剥离一次开头 BOM。中途行首 U+FEFF 由现有 yamlBudget 按普通标量字节处理。新增四个大输入回归、合法 BOM 与块标量内容、三个真实引擎入口及 1 GiB cgroup 验收。行首 BOM 超限分类为 422 config_invalid，保留结构错误文本及 errors.Is 身份 |
| 模糊测试 | FuzzPrecheckVsYAML 使用小预算和最长 4 KiB 输入，对成功通过预检且能被 yaml.v3 解析的输入核对 AST 节点总数。种子覆盖 BOM、块标量、引号、锚点、注释与 CR/NEL/LS/PS |
| P2-1 | Go 回归增加预检分配次数、YAML 字段遍历 steps/aliasSteps、规则集重放次数与缓存计费、DNS policy 索引与缓存零分配断言。R53 墙钟日志门限扩大五倍，通过三个独立测试进程取中位数。原有峰值、OOM、分配字节数与功能断言继续执行 |
| P2-2 | 当前 macOS 主机仅有 rootful Docker Desktop Linux 引擎。其部署自测已通过，真实 rootless/userns-remap 环境的完整执行标记为未验证 |

旧版预检在四个大夹具中的 pipe-explicit、pipe-auto、comment 返回 nil，space-flow 已返回复杂度错误。三个失败用例修复后通过。使用旧版 precheck.go 的只读 overlay 执行新增模糊测试种子，能复现 AST 节点数超预算。

## 测试口径

新增预检用例沿用订阅入口的结构限额，每次新增分配限制为 8 MiB，分配次数最多 4。R54 的直接预检墙钟中位数门限为 20 ms。

R53 原有 20/50/100 ms 的日志门限分别调整为 100/250/500 ms。每个计时选择器先执行原有完整回归，再以两个新进程重复相同选择器，按稳定的日志记录次序逐项计算三次中位数。公共 AWK 校验器会拒绝缺失运行、样本数量不一致、门限不一致和两次超时。它已通过单次离群、两次超时、门限等值、门限内、缺失样本和门限不一致六个合成用例。

容器逐项核对 `memory.max=1073741824`、`memory.swap.max=0`、`cpu.max=100000 100000`、`pids.max=256`，使用 UID 65532、只读根文件系统及离线网络。R54 每项峰值门限为 100 MiB，OOM 和 OOMKill 均要求为零。

## rootless 与 userns 状态

当前 Docker 引擎报告 Linux/aarch64。实际执行 `docker info --format '{{json .SecurityOptions}}'` 得到以下结果。

```json
["name=seccomp,profile=builtin","name=cgroupns"]
```

可用 context 为 default 与 desktop-linux，均指向本机 Docker Desktop。P2-2 的真实 rootless/userns-remap 引擎复验仍为未验证，后续需在对应 Linux 环境完整执行 `bash scripts/verify-deployment-selftest.sh` 并记录 SecurityOptions 与结果。

## 验收结果

- Go 1.27.5 下 `go test -race -count=1 ./...` 全部 19 个测试包通过，webui 包无独立测试。`go vet ./...` 与 Redis 工具 vet 通过。
- `FuzzPrecheckVsYAML` 运行 60 秒通过，完成 154,390 次执行，覆盖多文档 AST 计数，未产生失败语料。
- Compose 示例检查、browser gate self-test、Redis self-test、Python 优化模式六项测试和部署静态自测通过。
- `verify-deployment.sh`、`verify-deployment-selftest.sh` 完整通过，包含 Nginx 443/8443、IPv4/IPv6、default_server、Host、请求体边界、慢客户端和 systemd 单元语法验证。
- Linux amd64/arm64 二进制构建通过。离线发行包解包后，在 Linux 命名卷的 UID 1001、umask 0077、PATH 无 Go 环境运行两份完整部署验证脚本通过。

| 夹具 | memory.peak MiB | 门限 MiB | oom / oom_kill |
| --- | --- | --- | --- |
| 订阅字面量块 BOM | 36.43 | 100 | 0 / 0 |
| 订阅注释行 BOM | 38.48 | 100 | 0 / 0 |
| Clash 规则集注释行 BOM | 30.27 | 100 | 0 / 0 |
| 四种直接 Precheck 夹具及正向回归 | 30.80 | 100 | 0 / 0 |

四种大输入的直接 Precheck 三次中位数为 1.86–2.01 ms，单次新增分配 16–32 B。三个真实引擎入口和直接预检共 4 个独立 1 GiB cgroup 全部通过。

R53 脚本的 28 个独立 cgroup 全部通过，最高峰值 284.89 MiB。R47–R52 历史脚本的 171 个独立 cgroup 全部通过，最高峰值 184.86 MiB。共 203 个 cgroup 的 oom/oom_kill 均为零。

完整执行的命令如下。

```bash
go vet ./...
go vet ./scripts/testdata/redis-verify.go
go test -race -count=1 ./...
go test -fuzz=FuzzPrecheckVsYAML -fuzztime=60s ./internal/engine/yamlcheck
docker compose -f compose.yaml --env-file .env.example config --quiet
node scripts/browser-gate.mjs --self-test
python3 -I scripts/redis-gate.py --self-test
python3 -I -O scripts/testdata/test_redis_gate.py
bash scripts/verify-deployment-selftest.sh --static
umask 077
bash scripts/verify-resource-r54.sh
bash scripts/verify-resource-r53.sh
bash scripts/verify-resource-r52.sh
```

macOS 的完整部署门禁通过临时包装器调用另一 Linux 容器中的真实 systemd-analyze。Linux 非 root 离线验证沿用测试专用 curl 网络命名空间包装器，原脚本负责 HTTP、日志及耗时断言。包装器位于临时目录。P2-2 的真实 rootless/userns 环境仍待完成独立复验。

一次与模糊测试并行的全量 race 运行中，历史 TestR52InlineMergeBudget 墙钟耗时 21.60 ms，超过其 20 ms 门限。随后顺序执行全量 race、vet 与资源脚本全部通过，保留该次负载影响记录。

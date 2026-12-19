# R56 修复与验收记录

本轮基于 `main` 的 `498a54c`，在 `codex/r56-audit-fixes` 按 P0-1、P3-1 顺序实施。P0-1 单独提交为 `7bea05f`。

## 修复映射

| 项目 | 实现与回归 |
| --- | --- |
| P0-1 订阅 YAML 边界 | subscriptionYAML 在比较 raw/cleaned 长度与执行预检之前，通过 TrimStreamBOMs 规范化两个切片。validateYAMLAST 与 decodeYAMLAST 的入口也执行相同规范化 |
| P0-1 真实解析入口 | 130,000 项输入覆盖六种换行 LF/CR/NEL/LS/PS/CRLF、六种前缀 a/0/#/\|/-/; 及原文/Base64 两种形式，共 72 个组合。要求错误返回、零节点、排除重复键错误且新增分配低于 8 MiB |
| P0-1 AST 一致性 | subscriptionYAML、validateYAMLAST、decodeYAMLAST 分别验证原始多 BOM 输入按规范化后的普通标量解析，值与两个节点的树形结构一致，分配低于 8 MiB |
| P0-1 兼容性 | 保留 0–3 个流首 BOM、块标量内 U+FEFF、Base64 包裹合法配置及空 proxies 的多 BOM flow。既有中途 BOM 修复、重复键拒绝、R54 结构错误分类与 R55 规则集兼容性继续执行 |
| P0-1 引擎与容器 | 真实 Convert 覆盖 260,026 B 和完整 4,194,304 B 远程订阅，返回 502 parse_failed 且无输出。R56 资源脚本同时执行 R55 的五组规则集、预检与 R54 回归 |
| P3-1 独立计时门禁 | 选择为 R50、R51 各自补齐三进程校验。解析、规则集、引擎及数据库打开分别记录三个新进程的耗时，调用既有 AWK 校验器执行 200 ms 中位数门限 |

规则集路径继续使用同一个规范化切片执行预检、解码和文本回退。订阅 raw/cleaned 双路径、sameYAMLStructure、AcquireLargeParse 与原有结构限额均通过既有回归检查。

## 失败用例与修复证据

修复前，260 KiB 订阅直接解析新增分配为 61,623,120–63,992,184 B，并在分配完整 AST 后报重复键错误。真实 Convert 对相同规模输入分配 61,905,496 B，触发新增的 8 MiB 分配断言。三个 AST 边界用例均因原始输入解析为巨型 mapping 而失败。

新增模糊测试种子覆盖双 BOM、换行、前缀字符与 32 项 flow 的组合。沿用 R55 原始解码契约时，36 个新增种子均触发 AST 节点超过 30 的失败。修复后，模糊测试的解码器使用 TrimStreamBOMs 后的切片，并保留原有 nodeAllowance 16 与流首 BOM 不变性检查。

P3-1 先增加自测，基线 R50 脚本触发缺失计时门禁的失败。自测继续覆盖 AWK 六个指标前缀、单次离群、两次达到门限、门限不一致、指标不一致及缺失样本，并增加 R50/R51 的 AWK 挂载、调用及四个选择器的三进程配置检查。临时目录中的变异验证确认，分别恢复 R50/R51 基线脚本或移除数据库打开的第三次运行，均被自测拒绝，完整实现通过。

## 1 GiB 容器验收

资源脚本在 umask 0077 下依次执行，逐项核对 memory.max=1073741824、memory.swap.max=0、cpu.max=100000 100000 与 pids.max=256。常规夹具沿用 UID 65532、只读根文件系统、离线网络及原有 memory.peak、分配字节数、OOM/OOMKill 断言。R53 的受限 Linux root 属主夹具沿用原脚本。

| R56 夹具 | memory.peak MiB | 门限 MiB |
| --- | --- | --- |
| 130k 项订阅真实 Convert | 21.99 | 100 |
| 完整 4 MiB 订阅真实 Convert | 54.16 | 100 |
| 72 个原文/Base64 组合 | 21.28 | 100 |
| 三个 AST 边界与合法多 BOM | 18.43 | 100 |
| R55 三 BOM 规则集 Convert | 30.77 | 100 |
| R55 双 BOM 订阅 Convert | 37.80 | 100 |
| R55 规则集解析、Compiler 与兼容性 | 27.00 | 100 |
| R55 预检及合法输入 | 24.45 | 100 |
| R54 四种行首 BOM 与分类 | 30.30 | 100 |

R56 九个独立 cgroup 均通过，oom/oom_kill 均为零。完整 4 MiB 真实转换新增分配为 46,286,120 B，耗时 82.84 ms。

| 脚本 | 独立 cgroup 数 | 最高 memory.peak MiB | oom / oom_kill |
| --- | --- | --- | --- |
| R56 | 9 | 54.16 | 全部 0 / 0 |
| R55 | 5 | 38.31 | 全部 0 / 0 |
| R54 | 4 | 38.68 | 全部 0 / 0 |
| R53 | 28 | 289.13 | 全部 0 / 0 |
| R52 | 172 | 185.33 | 全部 0 / 0 |
| R51 | 124 | 173.38 | 全部 0 / 0 |
| R50 | 66 | 177.32 | 全部 0 / 0 |

共启动 408 个独立 cgroup，原有各项峰值门限均通过。R52、R51 各有一组 TestR51RestoreOwnership 因 UID 65532 跳过，其余 406 组实际执行并通过。R53 独立 Linux root 属主夹具通过。R50/R51 各新增一组数据库打开 cgroup，两个脚本各校验 10 个 R50 耗时中位数，全部低于 200 ms。

## 全量检查

Go 1.27.5 下依次执行全量普通测试与 race 测试，全部 19 个测试包通过，webui 包无独立测试。两项 go vet、Compose 示例检查、browser gate 自测、Redis 自测、Python 优化模式六项测试、部署静态自测和计时 AWK 自测全部通过。

FuzzPrecheckVsYAML 运行 60 秒通过，完成 146,617 次执行，新增 23 份覆盖语料，未产生失败语料。

## 验收命令

```bash
go vet ./...
go vet ./scripts/testdata/redis-verify.go
go test -count=1 ./...
go test -race -count=1 ./...
go test -fuzz=FuzzPrecheckVsYAML -fuzztime=60s ./internal/engine/yamlcheck
docker compose -f compose.yaml --env-file .env.example config --quiet
node scripts/browser-gate.mjs --self-test
python3 -I scripts/redis-gate.py --self-test
python3 -I -O scripts/testdata/test_redis_gate.py
bash scripts/verify-deployment-selftest.sh --static
bash scripts/testdata/test-resource-timing.sh
umask 077
bash scripts/verify-resource-r56.sh
bash scripts/verify-resource-r55.sh
bash scripts/verify-resource-r54.sh
bash scripts/verify-resource-r53.sh
bash scripts/verify-resource-r52.sh
bash scripts/verify-resource-r51.sh
bash scripts/verify-resource-r50.sh
```

## 未验证范围

当前 Docker Desktop 为 rootful Linux/aarch64，实测 SecurityOptions 为 `["name=seccomp,profile=builtin","name=cgroupns"]`。default、desktop-linux context 均使用本机引擎。真实 rootless/userns-remap 环境仍为未验证，需要在对应 Linux 环境执行完整部署自测并记录 SecurityOptions 与结果。

当前工作区缺少 node_modules，npm test 与 npm run typecheck 本轮未执行。浏览器门禁使用 self-test 模式。

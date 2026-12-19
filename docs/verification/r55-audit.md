# R55 修复与验收记录

本轮基于 `main` 的 `dbe64ed`，在 `codex/r55-audit-fixes` 按 P0-1、P2-1 顺序实施。P0-1 单独提交为 `d9b4586`。

## 修复映射

| 项目 | 实现与回归 |
| --- | --- |
| P0-1 连续流首 BOM | `yamlcheck.TrimStreamBOMs` 循环剥离连续的流首 U+FEFF，Precheck 在规范化后的切片上计费。中途行首 BOM 继续进入原有扫描器，R54 四种夹具及 ErrLineBOMStructure 身份均通过回归 |
| P0-1 规则集入口 | `parseClashPayloadItems` 使用同一个规范化切片执行预检、解码及文本回退。保留 AcquireLargeParse、CheckAST、CheckKeys 的执行顺序，覆盖 0–3 个开头 BOM 的正常 payload、文本规则与畸形 YAML |
| P0-1 订阅入口 | raw 预检补充双 BOM 密集 flow 拒绝回归。合法多 BOM 输入继续经过 raw/cleaned 双路径校验。真实 Convert 覆盖约 3.8 MB 的规则集和订阅输入及空输出断言 |
| P2-1 名称冲突 | 10,000 个名称逐一核对递增后缀与输出长度，保留 32 MiB 分配上限，增加最多 8 × 名称数 + 512 次分配的断言 |
| P2-1 fake-ip 正则 | 约 3.6 MB 正则在长度检查处分配次数为零，核对错误文本、4096/4097 B 边界及原有 2048 条数量限制 |
| P2-1 YAML merge | 保留 16 MiB 分配上限，增加预检 nodes ≤ 2、mergeCopies ≤ 50,000 与按夹具推导的 mergeSteps 上限，继续验证取消错误 |
| P2-1 R50 取消与打开数据库 | 解析取消在第 64 次 context 检查触发，要求最多 70 次检查内传播。资源用例核对取消或正常完成的具体结果。数据库预检继续限制读取次数，打开耗时交给容器中位数校验 |
| P2-1 空闲连接 | 使用 testing/synctest 虚拟时间验证持续读进度与 80 ms 空闲超时，同时核对 os.ErrDeadlineExceeded |

## 失败用例与变异验证

修复前的小预算双 BOM、三 BOM 用例均返回 nil，修复后返回结构预算错误。使用审查基线的 precheck.go 与 payload.go 执行只读 Go overlay，260,013 B 三 BOM 规则集的直接解析和 Compiler 路径分别分配 59,866,280 B、60,123,784 B 后返回 invalid Clash ruleset payload，新增的 8 MiB 分配门限与预检错误分类断言均失败。修复后对应容器分配分别为 648–896 B、268,616–268,728 B。

使用临时 overlay 把名称后缀起点重新设为 2，在同一个 500 节点控制夹具中，正常实现通过，变异实现分配 65,240,552 B、205,879 次并触发 collision budget exceeded。把 MaxMergeCopies 从 50,000 改为 500,000 后，节点访问达到 8/3、累计复制达到 350,000/300,000，新增 merge 计数断言失败。以上变异文件均位于临时目录，探针结束时自动回收。

模糊测试增加双 BOM、三 BOM 的 32 项根 flow、sequence、注释、mapping key 以及 CR/NEL/LS/PS 组合。保留原有 nodeAllowance 16，并增加专门的流首 BOM 不变性断言，要求多 BOM 输入与剥离后的输入返回相同预检结果。该断言在基线 overlay 上触发失败，覆盖节点余量可能掩盖的小型漏计。

## 墙钟与资源门禁口径

普通 Go 测试使用结果、分配和工作计数判断复杂度。R52 名称冲突、fake-ip 正则及 inline merge 的耗时在 1 GiB 资源容器中由三个新测试进程取中位数，门限分别为 100/20/20 ms。R50 解析、规则集、转换取消与数据库打开的中位数门限为 200 ms。原有分配字节数、memory.peak、oom 与 oom_kill 检查继续执行。

公共 AWK 校验器支持 R50–R55 指标。自动自测覆盖全部六个指标前缀、一次离群值、两次达到门限、门限不一致、指标不一致及缺失样本。R52 脚本新增数据库打开独立 cgroup，保持历史夹具的覆盖检查。R50/R51 脚本显式赋予临时目录与测试二进制读取执行权限，支持 umask 0077 下的 UID 65532 验收。

可控负载使用四个独立 CPU worker、GOMAXPROCS=2，七个受影响测试包各重复三次并全部通过，确认选择器均执行了测试。名称冲突单次实测达到 113.76 ms，同时分配和后缀断言通过。

## 1 GiB 容器验收

全部资源脚本在 umask 0077 下依次执行，逐项校验 memory.max=1073741824、memory.swap.max=0、cpu.max=100000 100000、pids.max=256。常规夹具使用 UID 65532、只读根文件系统、离线网络。R53 的独立 Linux root 属主夹具沿用原脚本的受限能力与合成临时目录。

| 脚本 | 独立 cgroup 数 | 最高 memory.peak MiB | oom / oom_kill |
| --- | --- | --- | --- |
| R55 | 5 | 37.76 | 全部 0 / 0 |
| R54 | 4 | 38.81 | 全部 0 / 0 |
| R53 | 28 | 291.29 | 全部 0 / 0 |
| R52，包含 R47–R51 历史夹具 | 172 | 185.30 | 全部 0 / 0 |
| R51 | 123 | 189.93 | 全部 0 / 0 |
| R50 | 65 | 163.62 | 全部 0 / 0 |

共启动 397 个独立 cgroup。R52 与 R51 各有一组 TestR51RestoreOwnership 因 UID 65532 跳过，其他 395 组实际执行并通过。R53 Linux root 属主夹具实际执行并通过。原有脚本各自的峰值门限全部通过，R55 每组峰值要求严格低于 100 MiB。

| R55 夹具 | memory.peak MiB | 门限 MiB |
| --- | --- | --- |
| 三 BOM 规则集真实 Convert | 34.38 | 100 |
| 双 BOM 订阅真实 Convert | 37.76 | 100 |
| 规则集直接解析、Compiler 及合法输入 | 26.63 | 100 |
| 双/三 BOM 直接预检及合法输入 | 24.68 | 100 |
| R54 四种行首 BOM 与分类回归 | 30.46 | 100 |

完整规模直接预检的输入为 3,800,010 B 与 3,800,013 B，新增分配均为 0 B，AllocsPerRun ≤ 4。订阅和规则集预检三进程中位数分别为 1.96 ms、1.51 ms。260 KiB 规则集直接解析与 Compiler 的中位数分别为 1.50 ms、1.55 ms。R54 四种夹具的预检中位数为 1.85–2.02 ms。

## 全量检查

Go 1.27.5 下依次执行全量普通测试与 race 测试，全部 19 个测试包通过，webui 包无独立测试。两项 go vet、Compose 示例检查、browser gate 自测、Redis 自测、Python 优化模式六项测试、部署静态自测和计时 AWK 自测全部通过。

FuzzPrecheckVsYAML 最终运行 60 秒通过，完成 116,897 次执行，新增 24 份覆盖语料，未产生失败语料。此前首次 60 秒运行完成 296,818 次执行并通过，随后补充了 32 项根 flow 的显式种子，再执行上述最终验证。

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
bash scripts/verify-resource-r55.sh
bash scripts/verify-resource-r54.sh
bash scripts/verify-resource-r53.sh
bash scripts/verify-resource-r52.sh
bash scripts/verify-resource-r51.sh
bash scripts/verify-resource-r50.sh
```

## 未验证范围

当前 Docker Desktop 为 rootful Linux/aarch64，SecurityOptions 实测为 `["name=seccomp,profile=builtin","name=cgroupns"]`，default 与 desktop-linux context 均为本机引擎。真实 rootless/userns-remap 环境的独立复验仍为未验证，需要在对应 Linux 环境完整执行部署自测并记录 SecurityOptions 与结果。

当前工作区缺少 node_modules，npm test 与 npm run typecheck 本轮未执行。浏览器门禁使用自测模式。

R54 记录的共享主机墙钟误报已由本轮 P2-1 整改。该历史观测保留在 R54 验收记录中，本轮使用上述确定性断言与受控资源中位数口径。

# 维护与发布

## 维护边界

项目运行时由 Go Gateway、Linkvirel、Redis 与 SubConverter 四个服务组成；短链由 Linkvirel 写入 Redis DB `0`。默认生产部署使用 [`compose.yaml`](../compose.yaml)，短链关闭时使用明确的 [`compose.disabled-short-links.yaml`](../compose.disabled-short-links.yaml)。外部 TLS 反向代理示例只描述项目外的入口，不属于 Compose 运行时。

发布、回滚和升级必须使用 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 中记录的外部依赖源 commit、OCI tag、manifest digest 和平台 digest。`scripts/runtime-image-contract.mjs` 是锁定外部镜像值和完整 release rollback runtime image 列表的唯一生成入口，Compose、部署和 release workflow 共同调用它。Gateway 发布工作流在推送 `vX.Y.Z` Git tag 时自动触发，也支持手动输入已有 tag 补跑，并同时推送 Docker Hub 与 GHCR；`docker.io/keleyaa/subweb` 和 `ghcr.io/keleyaa/subweb` 是等价来源，生产部署使用该发布证据中的不可变多平台 manifest digest。Git tag 是产品版本的唯一来源；`package.json` 仅描述 Node 工具链，不参与决定发布版本。不要使用 `latest`、产品版本标签或其他可变 tag 作为部署依据，也不要手工拼接外部镜像 digest。

发布工作流中的镜像扫描固定 trivy `v0.76.0`，与本地 `npm run verify:release` 使用的版本一致；不要依赖 `aquasecurity/trivy-action` 的默认版本。固定版本的目的不是改变扫描结论：锁定 digest 在该版本前后报告同样的结果，固定只是让结论可复现、与本地验证使用相同扫描器版本；漏洞库会更新，结果仍需以当次扫描为准，避免一次无关的扫描器升级决定发布范围。

## 发布前门禁

```sh
npm ci
npm run verify:ci
npm run verify:release
npm run verify:production-readiness
npm run verify:locks
npm run verify:docs
git diff --check
```

`verify:ci` 是 CI 与本地发布共用的 Docker 门禁，启用真实 Docker integration。`verify:release` 还执行 npm audit、浏览器验证、版本锁、production-readiness、Compose、文档、Gateway 镜像安全、锁定 runtime image 安全检查和 evidence gate；Go race、Go vet、构建和 `git diff --check` 是需要另行执行或由 CI job 覆盖的独立检查，不是该脚本自身的全部步骤。只有看到 release verifier 的明确 `release verification=passed` marker 才能判定成功；截断的长日志不算通过。

GitHub package publish job 需要 `packages: write` 权限。发布工作流必须先通过 `npm run verify:ci`，再使用版本锁生成的镜像和 rollback manifest；不要把个人访问令牌写入工作流。

## 备份与升级顺序

1. 在发布前运行 `npm run verify:integration`，用隔离栈验证两种模式。
2. 记录当前 checkout、Gateway digest、外部版本锁和 `./scripts/subweb.sh status`。启用短链时先执行 `./scripts/subweb.sh backup --output /absolute/path/backup.rdb`，并核对 Redis 版本兼容性。
3. 在相同部署目录准备目标 release 对应的脚本与版本锁，然后运行 `./scripts/subweb.sh upgrade --version vX.Y.Z`（或传入经核验的 `--image` digest）。该命令校验、拉取、启动后检查 SubConverter 的 `/base`，成功才写入 `.env`。新版 SubConverter 使用带镜像摘要的卷，旧卷不会自动删除。
4. 通过实际 HTTPS 入口验证合成订阅；启用短链时另测创建和跳转。
5. 若启动或验证失败，脚本尝试用原环境重新应用 Compose。它不倒退已发生的数据写入，也不替换当前 checkout；如需完整回退，恢复旧 release 的 Compose 文件和版本锁，并按 rollback manifest 核对完整镜像集合。不要删除 Redis 卷。

启用短链时同时核对 Linkvirel 和 Redis；关闭短链时仅运行 Gateway 与 SubConverter。常规升级保留 `redis-data` 卷。回滚到 SQLite 版本前须按[跨版本迁移](rollback-v1.md)处理数据。

## 仓库卫生

以下路径是本地或生成数据，不应提交：`.env`、`linkvirel.env`、`.runtime/`、`.mcp.json`、`.multiagents/`、`dist/`、`test-results/`、`playwright-report/`、数据库快照和 Docker 构建输出。提交前检查 staged diff、文件权限和敏感字段；不要执行 `cat .env`。文档变化必须通过 `npm run verify:docs`、Compose/version-lock/readiness gates 与 `git diff --check`。

## 依赖来源

第三方来源和锁定证据见 [第三方来源](third-party-sources.md)。SubConverter 的运行时权限、相对路径和本地 default config 要求见 [SubConverter 容器契约](../deploy/subconverter/README.md)。短链持久化由 Linkvirel 和 Redis 管理，Gateway 升级不需要替换 `redis-data` 卷。

## 镜像发布

主分支的 Docker release workflow 以一次 Buildx 构建同时发布 `docker.io/keleyaa/subweb` 与 `ghcr.io/keleyaa/subweb`。两个来源必须使用相同的提交标识、产品版本标签和多平台 manifest digest；`latest` 只作为平台兼容别名，不作为生产部署输入。生产 CLI 使用该发布对应的不可变多平台 manifest digest。首次创建 GHCR Package 后，维护者需要在 GitHub Package 设置中确认可见性和匿名拉取能力，这属于远端设置，不能仅靠本地测试证明。

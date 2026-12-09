# 维护与发布

## 维护边界

项目运行时由 Go Gateway、自包含 SubConverter（[`Dockerfile.subconverter`](../Dockerfile.subconverter)）以及可选短链层 Linkvirel、Redis 组成。基础层 [`compose.yaml`](../compose.yaml) 运行 Gateway 与 SubConverter 两服务；短链层 [`compose.shortlinks.yaml`](../compose.shortlinks.yaml) 追加 Linkvirel 与 Redis；托管层 [`compose.managed.yaml`](../compose.managed.yaml) 按需叠加。外部 TLS 反向代理示例只描述项目外的入口，不属于 Compose 运行时。

发布、回滚和升级必须使用 [`deploy/versions.lock.json`](../deploy/versions.lock.json) 中记录的外部依赖源 commit、OCI tag、manifest digest 和平台 digest。`scripts/runtime-image-contract.mjs` 是锁定外部镜像值和 release rollback runtime image 列表的唯一生成入口。

发布工作流在推送 `vX.Y.Z` Git tag 时自动触发（也支持手动输入已有 tag 补跑），执行单次多架构 Buildx 构建并同时推送至 Docker Hub 与 GHCR（包括 `subweb` Gateway 与 `subweb-subconverter` 两个不可变多平台 manifest digest），同时交叉编译静态 `subwebctl`（`linux/amd64`、`linux/arm64`）并打包零工具链部署归档（含固化 `deploy/images.env` 与 `SHA256SUMS`）。Git tag 是产品版本的唯一来源；`package.json` 仅描述 Node 工具链。

发布工作流中的镜像扫描固定 trivy `v0.76.0`，与本地 `npm run verify:release` 使用的版本一致。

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

`verify:ci` 是 CI 与本地发布共用的 Docker 门禁。`verify:release` 执行 npm audit、Go 质量测试与 `subwebctl` 构建、浏览器验证、版本锁、production-readiness、Compose、文档、Gateway 与 SubConverter 镜像安全、锁定 runtime image 安全检查和 evidence gate；Go race、Go vet、构建和 `git diff --check` 是需要另行执行或由 CI job 覆盖的独立检查。

GitHub package publish job 需要 `packages: write` 权限；不要把个人访问令牌写入工作流。

## 备份与升级顺序

1. 发布前运行 `npm run verify:integration`，用隔离栈验证两服务与四服务模式。
2. 启用短链时先执行 `./subwebctl backup --output /var/lib/subweb-backups/backup.rdb`。
3. 运行 `./subwebctl upgrade --version vX.Y.Z`（或传入新版发布包的 `--images-env` / 经核验的 `--image` digest）。升级失败会自动回滚至原 `.env` 与旧栈且保留 `redis-data` 卷。
4. 通过实际 HTTPS 入口验证合成订阅；启用短链时另测创建与跳转。

## 仓库卫生

以下路径是本地或生成数据，不应提交：`.env`、`linkvirel.env`、`.runtime/`、`.local/`、`.claude/`、`.agents/`、`.gemini/`、`.codex/`、`.cursor/`、`.windsurf/`、`.mcp.json`、`.multiagents/`、`.superpowers/`、`docs/superpowers/`、`docs/assets/`、`dist/`、`test-results/`、`playwright-report/`、`subwebctl`、数据库快照和临时文件。提交前检查 staged diff、文件权限和敏感字段；不要执行 `cat .env`。文档变化必须通过 `npm run verify:docs`、Compose/version-lock/readiness gates 与 `git diff --check`。

## 依赖来源与镜像发布

第三方来源和锁定证据见 [第三方来源](third-party-sources.md)。SubConverter 的只读镜像契约见 [SubConverter 容器契约](../deploy/subconverter/README.md)。主分支 release workflow 同时发布 `docker.io/keleyaa/subweb`、`ghcr.io/keleyaa/subweb` 及配套 `subweb-subconverter`，`latest` 仅作平台兼容别名，不作为生产部署输入。

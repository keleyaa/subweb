# 回滚到 v1.2.0（SQLite）与再前滚

v3 使用 Linkvirel + Redis DB `0`，v1.2.0 使用 Gateway 内嵌 SQLite。**只回退镜像不会迁移短链。** 先在隔离 Linux Docker 主机用合成数据演练，再安排停写窗口。以下操作不适用于常规 v3 版本回退。

## 准备与最终快照

- 准备相互独立的 v3 与 v1.2.0 checkout、配置和 Compose 项目。v3 按当前[镜像锁和发布凭据](maintenance.md)准备；v1.2.0 的 Git tag 指向 `5641bec81499917a0a438db483fecfa245026e3d`，使用该 checkout 的 Compose、版本锁及配置字段。
- 从已保存的 v1.2.0 发布记录取得并核对 Gateway 的完整 `repository@sha256:…`，设为 `V1_IMAGE`。不要把 `latest` 或可变标签当作回滚依据。若没有可核对的历史镜像，可在隔离环境从上述确切 commit 和锁定基础镜像本地构建、记录并使用其完整镜像 ID；构建物不等于原发布制品。无法取得任一可信镜像时停止回滚。
- 在仓库外建权限 `0700` 的工作目录。所有数据库、TSV、校验值及配置只在受限存储中传输和保存。短链目标 URL 可能含 Token。下文的 `WORK` 是已创建的绝对路径；涉及 UID/GID 的命令假定是 Linux rootful Docker、无 user namespace remap，并以 root 运行。
- 切换前先阻止生产短链写入，停掉 v3 Gateway 与 Linkvirel，但让 Redis 继续运行以生成最终 RDB。若由 systemd 管理，先计划暂停备份任务及应用编排；不要让其在迁移中自行重启写入端。保留原 v3 配置、镜像和 `redis-data` 卷，不将其交给演练项目。

在原 v3 checkout、核对 Compose 项目后生成最终快照：

```sh
./scripts/subweb.sh backup --output "$WORK/pre-rollback.rdb"
```

受限传输 RDB 及 `.sha256`、`.keys` 到隔离环境。在隔离环境核对 SHA-256（sidecar 只含摘要）：

```sh
printf '%s  %s\n' "$(cat "$WORK/pre-rollback.rdb.sha256")" "$WORK/pre-rollback.rdb" | sha256sum -c -
```

## 在隔离环境恢复并转换

1. 在隔离主机先启动已配置的 v3 短链栈，使用演练专用域名、loopback 端口和全新的 Compose 项目及 Redis 卷，不接外层入口。这里两个运维脚本直接使用 `COMPOSE_PROJECT_NAME`，不要换成会清除该变量的 `subweb.sh`。将示例项目名替换为隔离栈实际使用的同一个名字，核对 `ps redis` 返回的是演练 Redis 且没有业务数据后，才执行恢复和导出：

   ```sh
   export COMPOSE_FILE=compose.yaml COMPOSE_PROJECT_NAME=subweb-rollback-source
   docker compose --env-file .env ps redis
   ./scripts/operations/restore-links.sh --backup "$WORK/pre-rollback.rdb" --confirm-stop-writes
   ./scripts/operations/export-links-for-v1.sh --output "$WORK/links.tsv"
   ```

   恢复命令需要目标 Redis 容器已存在，会核对 RDB 和 `.keys` 键数；若 TTL 已经过期导致计数不符，不要删除 `.keys` 强行通过。由仍具权威数据的源生成更近的停写快照，或停止切换并人工核对。导出只包含活动短链，过滤历史 `myurl:` 索引；无可导出记录、格式错误或键在导出期间过期时，按失败处理。核对导出行数和 `links.tsv.sha256`，不打印 TSV 内容。
2. 在 `WORK` 内创建仅容器 UID/GID `65532` 可写的子目录，父目录仍保持 root 专用 `0700`。用 v1.2.0 Gateway 将 TSV 导入全新 SQLite 并校验；通过标准输入传 TSV，不放宽宿主机文件权限：

   ```sh
   install -d -o 65532 -g 65532 -m 0700 "$WORK/sqlite"
   test ! -e "$WORK/sqlite/links.db" || exit 1
   docker run --rm -i --network none \
     --mount "type=bind,src=$WORK/sqlite,dst=/migration" "$V1_IMAGE" \
     --import-links -db /migration/links.db -input - < "$WORK/links.tsv"
   docker run --rm --network none \
     --mount "type=bind,src=$WORK/sqlite,dst=/migration" "$V1_IMAGE" \
     --verify-links -db /migration/links.db
   ./scripts/operations/compare-link-sources.sh \
     --db "$WORK/sqlite/links.db" --export "$WORK/links.tsv"
   ```

   确认 `verify=ok`，`identical` 等于 TSV 记录数，且两边的独有记录、URL 与到期时间差异均为零。到期时间从毫秒向下取整到秒，最多提前 999 ms；永久短链记为 `0`。生成可独立传输的 SQLite 快照，不直接复制主数据库文件：

   ```sh
   docker run --rm --network none \
     --mount "type=bind,src=$WORK/sqlite,dst=/migration" "$V1_IMAGE" \
     --backup-links -db /migration/links.db -out /migration/rollback.db
   ```
3. 验证通过后，才在维护窗口切换部署。在 **v1.2.0 checkout** 中使用新建的 Compose 项目及其空 `links-data` 卷，把项目名设为 `V1_PROJECT`，配置中把 `SUBWEB_IMAGE` 指向上面核对的制品并预先加载镜像；保持该 Gateway 停止。将 `rollback.db` 安全传至目标主机同样受限的 `WORK/sqlite`，核对传输前后 SHA-256，确认快照属主为 `65532:65532`、权限为 `0600`，再运行：

   ```sh
   docker compose -p "$V1_PROJECT" -f compose.yaml run --rm -T --no-deps --pull never \
     -v "$WORK/sqlite:/migration" gateway \
     --restore-links -db /data/links.db -in /migration/rollback.db -confirm-stop-writes
   ```

   确认 `restore=ok` 和记录数，启动 v1.2.0 并先验证 APP、API、SHORT 的健康、转换和短码实际跳转，再恢复生产入口与写入。保留 v3 Redis 原卷、最终 RDB、v1 SQLite 快照和两端的部署证据。

## 再前滚

v1.2.0 承接写入后，**其 SQLite 是当前权威数据**。不要在旧 v3 Redis 上直接导入全量 SQLite：原来就在 Redis 的码也会触发冲突，即使目标 URL 相同；跳过冲突会掩盖回滚期间的变化。

1. 再次停写，在 v1.2.0 checkout 停止 Gateway。使用相同 v1 项目的 `links-data` 卷，经 v1 CLI 生成经过校验的一致快照（不直接复制运行中的 SQLite 主文件）：

   ```sh
   docker compose -p "$V1_PROJECT" -f compose.yaml run --rm -T --no-deps --pull never \
     -v "$WORK/sqlite:/migration" gateway \
     --backup-links -db /data/links.db -out /migration/forward.db
   docker compose -p "$V1_PROJECT" -f compose.yaml run --rm -T --no-deps --pull never \
     -v "$WORK/sqlite:/migration" gateway --verify-links -db /migration/forward.db
   ```

2. 在 v3 checkout 为再前滚准备**独立项目与全新的 Redis 命名卷**。先核对 Redis DB `0` 为空、配置使用已验证的 v3 Gateway 镜像（脚本需要 `.env` 中明确的 `SUBWEB_IMAGE`），且不接生产入口。将快照置于和上面相同的受限子目录，核对传输前后 SHA-256，并保留快照属主 `65532:65532` 和权限 `0600`，使 v3 Gateway 能读取。将示例项目名替换成已核对的再前滚项目实际名称，再导入：

   ```sh
   export COMPOSE_FILE=compose.yaml COMPOSE_PROJECT_NAME=subweb-forward-target
   docker compose --env-file .env ps redis
   ./scripts/operations/import-sqlite-links.sh \
     --db "$WORK/sqlite/forward.db" --confirm-stop-writes
   ```

   脚本会停写、检查短码冲突、导入并核对 URL 与有效期，然后拉起目标栈。意外出现冲突或导入错误时保持入口阻断，先核对目标 Redis 状态；不能假设失败自动撤销已写入的记录。
3. 确认迁移的活动记录数量、短链跳转、到期行为和转换都符合预期，再切换实际 HTTPS 入口并解除停写。保留原 v3 卷和 v1 卷，不把覆盖或清卷作为再前滚步骤。

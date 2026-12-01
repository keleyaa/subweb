# 回滚到 v1.2.0（SQLite）与再前滚

v3 使用 Linkvirel + Redis DB `0`；v1.2.0 使用 Gateway 内嵌 SQLite。跨版本回滚必须带走短链数据，不能只回退镜像。

## 前提

- 已用 `scripts/subweb.sh backup` 生成 `.rdb`、`.sha256`、`.keys` 三件套。
- 回滚期间保持 `redis-data` 卷冻结，不要启动 v3 的 Redis 写入。
- 回滚操作会停止写入；安排维护窗口。

## 回滚步骤

1. 冻结并留证：
   ```sh
   ./scripts/subweb.sh backup --output /var/lib/subweb-backups/pre-rollback.rdb
   ```
2. 在隔离主机导出 v1 兼容 TSV（不要在生产 Redis 上直接跑迁移写操作）：
   ```sh
   scripts/operations/export-links-for-v1.sh --output /var/lib/subweb-backups/links.tsv
   ```
3. 用 v1.2.0 镜像把 TSV 导入全新 SQLite：
   ```sh
   docker run --rm -v /var/lib/subweb-backups:/backup \
     ghcr.io/keleyaa/subweb@sha256:68e3eb53... \
     --import-links -db /backup/rollback.db -input /backup/links.tsv
   docker run --rm -v /var/lib/subweb-backups:/backup \
     ghcr.io/keleyaa/subweb@sha256:68e3eb53... \
     --verify-links -db /backup/rollback.db
   ```
4. 切回 v1.2.0 Compose 与镜像，把 `rollback.db` 恢复进 `links-data` 卷后启动。
5. 保持 `redis-data` 原样保留，用于再前滚。

## 再前滚

回滚期间 v1 产生的短链用 v1.2.0 的 `--backup-links` 取一致快照，再按 H2 流程导入 v3 Redis：

```sh
scripts/operations/import-sqlite-links.sh --db /path/links.db --confirm-stop-writes
```

- v1 期间新建的码在 Redis 中不存在，归类为 new。
- 出现 short-code 冲突时脚本在写入前中止，转人工裁决。
- 数据损失窗口：冻结时刻到回滚完成之间没有写入；回滚期间的写入通过上述再前滚带回。

## 注意

- TSV 到期时间使用 `floor(PEXPIRETIME / 1000)`，最多提前 999ms，不会延长有效期。
- 永久短链到期时间记为 `0`。
- 出现非 string 类型、非法短码、值含制表/换行、导出时已过期时脚本 fail closed，不得宣称迁移完整。

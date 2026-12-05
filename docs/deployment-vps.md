# 单台 Linux VPS 部署

本页定义主机层部署合同。应用仍由仓库的 `scripts/subweb.sh` 和锁定的 Compose/release 合同负责；systemd 不实现第二套部署逻辑。支持 Debian 12 和 Ubuntu 24.04 LTS，使用 systemd、Docker Engine 27+、Docker Compose v2 和外部 Nginx。TLS、DNS、SSH、主机防火墙和证书续期属于管理员职责。

> **验收范围：**应用与备份的锁已迁到专用目录，并通过只读 Linux 容器回归；尚未在 Linux 主机上完整验收 systemd 安装、启停和定时备份。启用短链时，release 切换会保留与 `.env` 配对的 `linkvirel.env`。

## 主机布局和权限

- `/opt/subweb`：经过审查的 release checkout，由 `root:subweb` 持有，目录 `0750`。
- SubConverter 的公开绑定挂载文件对容器 UID/GID `101` 可读，仅日志监督脚本还需可执行；宿主机安装目录仍为 `0750`。
- `/opt/subweb/.env`：普通非符号链接文件，所有者 `subweb:subweb`，权限 `0600`。
- `/opt/subweb/linkvirel.env`：仅短链模式需要，与 `.env` 一起生成及保留。绑定挂载文件为 `0444`，供非 root 的 Linkvirel 读取；宿主机安装目录 `0750` 限制访问。
- `/opt/subweb/.runtime`、`/opt/subweb/.local`：`subweb:subweb`、`0700`，用于验证器或本地运行时状态。
- `/var/lib/subweb-locks`：安装器创建的 `root:root`、`0700` 专用目录。systemd 和管理员通过已安装脚本操作 `.env` 或 `deploy/versions.lock.json` 时使用同一锁；release 树和这些文件不需加入 systemd 写入白名单。其他路径的普通 checkout 继续使用相邻的锁。
- `/var/lib/subweb-backups`：`subweb:subweb`、`0700`；自定义 `BACKUP_DIRECTORY` 和 `BACKUP_REMOTE_MOUNT` 只能位于 `/var/lib/subweb-backups` 或 `/mnt/subweb-backups`，以符合 systemd backup unit 的 `ReadWritePaths`；若使用远端挂载，备份目录还必须位于挂载点之下。
- `/etc/subweb/backup.env`：`root:root`、`0600`，只存备份策略和 age recipient/identity 路径，不存数据库密钥。

主机安装只支持固定根目录 `/opt/subweb`；`SUBWEB_ROOT` 的其他值会被拒绝。安装命令不会生成 `.env`，也不会删除现有 Compose volume。首次安装前，release checkout 中必须已有普通非符号链接的 `.env`；启用短链时需同时生成同一目录下的 `linkvirel.env`；升级会优先保留已安装的一对文件。缺少相应的短链配置时会在切换前停止：

```sh
sudo SUBWEB_SOURCE=/srv/releases/subweb-vX.Y.Z \
  /srv/releases/subweb-vX.Y.Z/scripts/vps/install.sh
sudo /opt/subweb/scripts/vps/check-host.sh
```

`install.sh` 创建受限的 `subweb` 系统用户来持有 `.env`、运行时状态和备份目录，但绝不授予该长期账户 Docker 访问。Docker Compose 编排仅通过 root-owned 的 hardened systemd units 进行；这些 units 使用 `User=root`，安装 systemd、logrotate 和 Nginx 配置，执行 `systemctl daemon-reload`，但不会启动此前未运行的应用。这不影响已经运行的服务按升级流程恢复。

## systemd 生命周期

`subweb.service` 是唯一的应用 owner：它作为 root-owned systemd 编排边界调用 `/opt/subweb/scripts/subweb.sh up` 和 `down`，启动失败最多按 systemd 的 `StartLimitBurst=3` 保护，不会执行 `down --volumes`。普通停止、重启和升级均保留 `redis-data` 命名卷。systemd 管理命令：

```sh
sudo systemctl enable --now subweb.service
sudo systemctl status subweb.service
sudo systemctl restart subweb.service
sudo systemctl stop subweb.service
sudo journalctl -u subweb.service -n 200 --no-pager
```

升级前先把新 release 放入 `/srv/releases`，核对 release 对应的 Git tag 和不可变 Gateway manifest digest。迁移锁路径时，应在维护窗口内让旧版运维命令退出，再用安装器一并更新脚本和 unit；不要让新旧两套脚本并行访问同一部署，也不要手动清理仍在使用的锁：

```sh
sudo systemctl stop subweb.service
sudo SUBWEB_SOURCE=/srv/releases/subweb-vX.Y.Z \
  /srv/releases/subweb-vX.Y.Z/scripts/vps/install.sh
sudo /opt/subweb/scripts/vps/check-host.sh
sudo systemctl start subweb.service
```

安装器切换脚本与 unit，并保留部署配置，不会替你选择新镜像。如果 Gateway 或外部镜像锁发生变化，应在停机维护窗口内，装好目标 release 后先按 [Compose 升级流程](deployment-docker.md#6-升级备份与恢复) 切换镜像，再交还 systemd 管理。若新版本启动失败，保留旧 checkout 和 `redis-data` 卷，按 [维护与发布](maintenance.md#备份与升级顺序) 回退；不要删除卷或覆盖数据库文件。

## 备份和恢复验证

仅启用短链时执行本节。安装器根据保留的 `.env` 启用或禁用两个 timer；首次安装请在备份策略配置完成后启动 timer。

备份使用 `subweb.sh backup` 生成 Redis RDB 一致性快照（定时备份沿用 `.db` 或 `.db.age` 文件名，不代表 SQLite），然后必须满足以下至少一个条件后才允许 retention 删除旧备份：

1. 配置 `AGE_RECIPIENT`，在保留前把备份加密；或
2. 配置已挂载的 `BACKUP_REMOTE_MOUNT`，并且 `BACKUP_DIRECTORY` 位于该挂载点下；两个路径都必须位于 systemd 允许写入的 `/var/lib/subweb-backups` 或 `/mnt/subweb-backups` 目录树内。

配置模板位于 [`deploy/vps/backup.env.example`](../deploy/vps/backup.env.example)：

```sh
sudo install -o root -g root -m 0600 deploy/vps/backup.env.example /etc/subweb/backup.env
sudoedit /etc/subweb/backup.env
sudo install -d -o subweb -g subweb -m 0700 /var/lib/subweb-backups
```

`subweb-backup.timer` 每日 03:15 运行，带 15 分钟随机延迟；`subweb-backup-verify.timer` 每月第一个星期日 04:15 在隔离 Docker 容器中校验最新数据库快照（`redis-check-rdb` 完整性检查），若备份加密则先使用 `AGE_IDENTITY_FILE` 解密到 root 专用的 `/run/subweb-backup-verify` 临时工作区。该路径对本机 Docker daemon 可见，验证后清理；备份源在验证单元中只读。如果配置了远端备份，验证前必须确认远端文件系统实际挂载；未挂载会报错，不会回退到同名本地目录。两者均设置 `Persistent=true`，主机离线后会在恢复时补跑。

```sh
sudo systemctl enable --now subweb-backup.timer subweb-backup-verify.timer
sudo systemctl start subweb-backup.service
sudo systemctl start subweb-backup-verify.service
sudo journalctl -u subweb-backup.service -u subweb-backup-verify.service --since today --no-pager
```

定时验证只检查快照，不写生产卷。真正恢复前，确认目标 Compose 项目与 `redis-data` 卷、校验快照并保留当前备份；`.db.age` 须先在受限目录中解密。生产写入停止需要单独确认：

```sh
sudo /opt/subweb/scripts/subweb.sh restore \
  --backup /var/lib/subweb-backups/subweb-links-YYYYMMDDTHHMMSSZ-UNIQUE.db \
  --confirm-stop-writes
```

恢复脚本保留恢复前卷快照。若恢复报错，先确认当前数据与容器状态，不要假定已经自动回滚。任何删除 volume 的操作都是独立的、人工确认的灾备动作，不属于 systemd、定时备份或升级流程。

## 日志、磁盘和外部 TLS

Compose 已为所有服务固定 `json-file`：每个容器 `10m`、最多 `3` 个文件。主机层的 `/etc/logrotate.d/subweb` 仅轮转可选的 `/var/log/subweb/*.log`，不直接操作 Docker 数据目录。管理员必须监控 `/var/lib/docker` 和备份文件系统；`check-host.sh` 固定检查 `/opt/subweb` 所在文件系统。它要求该文件系统至少有 10 GiB 可用空间；`MIN_FREE_KIB` 只接受非负十进制整数，调整后不应低于发布容量需求。

Nginx 模板位于 [`deploy/nginx/subweb.conf`](../deploy/nginx/subweb.conf)，由安装器链接到 `/etc/nginx/sites-enabled/subweb`，无需重复创建。模板只代理到 `127.0.0.1:18080`，保留 Host 和转发链，并把 HTTP 重定向到 HTTPS。启用前更新 HTTP 和 HTTPS 的 `server_name`、证书路径和端口；仅转换部署移除 SHORT 域名。按实际代理网段配置 `TRUSTED_PROXY_CIDR`；不要把容器端口绑定到公网。

```sh
sudo nginx -t
sudo systemctl reload nginx
```

## 首次部署检查表

1. DNS 已指向 VPS，SSH 仅允许密钥认证，防火墙只开放 SSH、80、443。
2. Docker Engine、Compose v2、Node.js 24+、Nginx、systemd 及 `age`（若加密）已安装。`configure.sh` 必须先用本机 Node 校验 `deploy/versions.lock.json` 并生成受管 runtime 镜像设置，缺少或版本过低时会在请求 Turnstile Secret Key 前停止。
3. `SUBWEB_SOURCE` 来自已审查且不含符号链接或运行时状态目录的 release，Gateway 使用 release 对应的不可变 manifest digest。
4. `.env` 已由 `configure.sh` 生成，作为普通非符号链接文件存在于 release 或现有安装中，并通过 `check-host.sh` 的 `0600` 检查。
5. Nginx `nginx -t`、`scripts/subweb.sh verify`、systemd status 和实际 HTTPS 入口检查均通过：APP、API 都要检查；启用短链时再检查 SHORT。
6. 磁盘及证书续期监控均已启用。仅短链模式需要备份与验证 timer。

## 故障与灾备证据

每次首次部署、升级、回滚或灾备演练至少保留：release tag、Gateway digest、`git rev-parse HEAD`、`systemctl status`、`subweb.sh status`、备份路径及 SHA-256、验证命令输出、Nginx 配置测试结果和发生时间。不要把 `.env`、数据库密钥、Turnstile 私钥、age identity 或完整短码写入工单、日志或截图。

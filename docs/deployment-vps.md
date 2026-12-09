# 单台 Linux VPS 部署

本页说明如何在单台 Linux VPS（Debian 12 / Ubuntu 24.04 LTS）上将 Subweb 发布包接入 `systemd`、定时备份和外部 Nginx。应用编排、镜像校验和备份恢复全部由单一静态二进制 `/opt/subweb/subwebctl` 完成，宿主机无需安装 Node.js 或 GitHub CLI。

## 1. 目录与权限建议

- `/opt/subweb`：解压后的发布包目录（含 `subwebctl`、`compose.yaml`、`compose.shortlinks.yaml`、`compose.managed.yaml`、`deploy/`），目录权限 `0750`。
- `/opt/subweb/.env`：`subwebctl init` 生成的普通非符号链接文件，权限 `0600`。
- `/opt/subweb/linkvirel.env`：仅启用短链时由 `subwebctl init` 生成（权限 `0444`，由 `0750` 上级目录保护访问）。
- `/var/lib/subweb-backups`：短链 Redis RDB 快照目录（权限 `0700`）；可选挂载远端存储路径 `/mnt/subweb-backups`（在 `/etc/subweb/backup.env` 中配置 `BACKUP_DIR` / `BACKUP_REMOTE_MOUNT`）。

## 2. 安装发布包与 systemd 单元

```sh
sudo install -d -m 0750 /opt/subweb
sudo tar -xzf subweb-vX.Y.Z-linux-amd64.tar.gz -C /opt/subweb
cd /opt/subweb
sudo ./subwebctl init
sudo ./subwebctl doctor
sudo ./subwebctl up
```

部署完成后，按需安装仓库随附的参考 systemd 单元与 logrotate 配置：

```sh
sudo install -m 0644 /opt/subweb/deploy/systemd/subweb.service /etc/systemd/system/
sudo install -m 0644 /opt/subweb/deploy/systemd/subweb-backup.service /etc/systemd/system/
sudo install -m 0644 /opt/subweb/deploy/systemd/subweb-backup.timer /etc/systemd/system/
sudo install -m 0644 /opt/subweb/deploy/systemd/subweb-backup-verify.service /etc/systemd/system/
sudo install -m 0644 /opt/subweb/deploy/systemd/subweb-backup-verify.timer /etc/systemd/system/
sudo install -m 0644 /opt/subweb/deploy/logrotate/subweb.conf /etc/logrotate.d/subweb
sudo systemctl daemon-reload
sudo systemctl enable --now subweb.service
```

- `subweb.service` 调用 `/opt/subweb/subwebctl up --no-pull` 与 `down`，绝不执行 `down --volumes`。
- 启用短链时，同时开启每日备份与定期核验定时器：

```sh
sudo install -d -m 0700 /var/lib/subweb-backups
sudo systemctl enable --now subweb-backup.timer subweb-backup-verify.timer
```

## 3. 配置外部 Nginx 与 TLS

安装安全头片段与站点模板（参考 [`deploy/nginx/subweb.conf`](../deploy/nginx/subweb.conf) 和 [外部 TLS 反向代理示例](deployment-nginx.md)）：

```sh
sudo install -m 0644 /opt/subweb/nginx/snippets/security-headers.conf /etc/nginx/snippets/security-headers.conf
sudo install -m 0644 /opt/subweb/deploy/nginx/subweb.conf /etc/nginx/sites-available/subweb
sudo ln -sf /etc/nginx/sites-available/subweb /etc/nginx/sites-enabled/subweb
# 按实际域名与证书路径编辑 /etc/nginx/sites-available/subweb，并配置外层访问认证
sudo nginx -t
sudo systemctl reload nginx
```

## 4. 升级与恢复

升级时先备份短链数据（若启用短链），再用新版发布包或 `--version vX.Y.Z` 执行原子升级：

```sh
sudo /opt/subweb/subwebctl backup --output /var/lib/subweb-backups/subweb-links-$(date -u +%Y%m%dT%H%M%SZ).rdb
sudo /opt/subweb/subwebctl upgrade --version vX.Y.Z
sudo /opt/subweb/subwebctl verify
```

如需恢复短链 RDB 快照（必须显式确认停止写入）：

```sh
sudo /opt/subweb/subwebctl restore \
  --backup /var/lib/subweb-backups/subweb-links-YYYYMMDDTHHMMSSZ.rdb \
  --confirm-stop-writes
```

## 5. 上线前核对清单

1. DNS 已指向 VPS，SSH 仅允许密钥登录，防火墙仅放行 SSH、80、443。
2. 宿主机已安装 Docker Engine 27+、Docker Compose v2 和外部 Nginx（无需 Node.js 或 `gh`）。
3. `/opt/subweb/.env` 为普通 `0600` 文件，且 `./subwebctl doctor` 与 `./subwebctl verify` 全部通过。
4. 外部 Nginx 已启用 HTTPS 证书和访问控制（Cloudflare Access / VPN / Basic Auth），并设置正确的 `TRUSTED_PROXY_CIDR`。
5. 通过真实 HTTPS 域名验证 APP、API（及短链启用时的 SHORT）的 `/healthz` 和合成订阅转换。

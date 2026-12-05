# 外部 TLS 反向代理示例

该文件只描述项目外的 TLS 入口，不是 Subweb 的 Compose 服务，也不负责启动或更新任何容器。生产部署仍以 [`compose.yaml`](../compose.yaml) 和 [`deployment-docker.md`](deployment-docker.md) 为准。

下面的 Nginx 配置将 APP、API 和 SHORT 三个 HTTPS 主机转发到 Gateway 唯一的 loopback 端口。请将域名、证书路径和端口替换为实际值；证书续期、80/443 端口、防火墙和公网 DNS 由部署者负责。启用配置前，请将仓库的 `nginx/snippets/security-headers.conf` 安装到外部 Nginx 的 `/etc/nginx/snippets/security-headers.conf`，或相应修改 `include` 路径。

```nginx
upstream subweb_gateway {
    server 127.0.0.1:18080;
}

server {
    access_log off;
    listen 80;
    server_name app.example.com api.example.com short.example.com;
    return 301 https://$host$request_uri;
}

server {
    access_log off;
    listen 443 ssl http2;
    server_name app.example.com api.example.com short.example.com;

    ssl_certificate /etc/letsencrypt/live/app.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/app.example.com/privkey.pem;
    include /etc/nginx/snippets/security-headers.conf;

    location / {
        proxy_pass http://subweb_gateway;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header Connection "";
        proxy_read_timeout 60s;
    }
}
```

Gateway 只信任显式配置的外层代理 CIDR。不要把 `0.0.0.0/0`、`::/0` 或任意公网网段配置为可信代理；代理必须保留原始 Host，并将所有已启用域名转发到同一个 Gateway 端口。启用短链时，`server_name` 必须与 `APP_DOMAIN`、`API_DOMAIN`、`SHORT_DOMAIN` 完全对应；关闭短链时不要配置 SHORT 域名或 SHORT 虚拟主机。

示例未包含认证策略。对外开放前必须按 [安全边界](security.md) 配置访问控制，并检查代理、CDN 和错误日志不会保存原始客户端 IP、查询字符串或短码。示例关闭 Nginx access log，不能替代对其他日志出口的检查。

启用 Nginx 前先执行 `nginx -t`；加载配置后再通过**实际 HTTPS 域名**分别检查 APP 和 API 的 `/healthz`、APP 首页，以及一条合成订阅的转换与复拉。启用短链时额外检查 SHORT 的 `/healthz`，并使用非敏感目标验收短链创建和跳转。仅转换部署不验收 SHORT。

`./scripts/subweb.sh status` 只检查 Compose 服务；`npm run verify:integration` 应在隔离环境执行，不会验证现场 DNS、证书、Nginx 路由或已安装实例。

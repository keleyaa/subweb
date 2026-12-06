# Subweb 文档

按任务选择入口；运行时配置与镜像引用以 Compose 和[版本锁](../deploy/versions.lock.json)为准。

## 使用与部署

- [部署总览](deployment.md)：选择生产或开发方式，核对域名。
- [Docker 部署](deployment-docker.md) · [外层 Nginx](deployment-nginx.md) · [Linux VPS 与 systemd](deployment-vps.md)
- [本机源码开发](deployment-local.md) · [配置](configuration.md) · [远程规则来源](remote-config-sources.md)

## 架构与运维

- [架构](architecture.md) · [安全边界](security.md) · [容器部署合同](deployment-integration-baseline.md)
- [运维与数据备份](operations.md) · [维护与发布](maintenance.md) · [SubConverter 容器](../deploy/subconverter/README.md)
- [第三方来源](third-party-sources.md) · [接口设计](interface-design.md) · [产品与验收约束](architecture-prd.md)

## 在办交付

- [订阅体验升级 PRD 与逐项验收](subscription-delivery.md)
- [客户端直拉配置：PRD 与逐项验收](client-direct-delivery.md)
- [私有 DNS 与 ECH 保真：本地交付 PRD](dns-ech-delivery.md)

## 验证与历史迁移

- [本地质量审查与复核记录](quality-review.md)

- [Docker 集成](validation/docker-integration.md) · [本地开发契约](validation/local-dev.md) · [浏览器与客户端验收](validation/interface.md)
- [跨版本回滚到 v1.2.0 与再前滚](rollback-v1.md) · [Linkvirel 历史评估](validation/linkvirel-spike.md)

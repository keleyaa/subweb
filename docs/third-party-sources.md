# 第三方来源

| 组件 | 上游 | 用途 |
| --- | --- | --- |
| Subweb | [stilleshan/subweb](https://github.com/stilleshan/subweb) | 前端起源，本仓库独立维护 |
| SubConverter-Extended | [Aethersailor/SubConverter-Extended](https://github.com/Aethersailor/SubConverter-Extended) | 独立订阅转换服务 |
| Linkvirel | [youshandefeiyang/Linkvirel](https://github.com/youshandefeiyang/Linkvirel) | 可选短链服务 |
| Redis | [redis/redis](https://github.com/redis/redis) | 短链持久化 |
| 得意黑（Smiley Sans） | [atelier-anchor/smiley-sans](https://github.com/atelier-anchor/smiley-sans) | 本地展示字体，[SIL OFL](../public/fonts/SMILEY-SANS-OFL.txt) |

生产外部服务的精确锁定的上游版本、源码提交、OCI 引用和各平台 digest 以 [版本锁](../deploy/versions.lock.json) 为准。Go 构建镜像也记录在那里；其余构建与基础镜像见 [Dockerfile](../Dockerfile)，JavaScript 包版本见 [package-lock.json](../package-lock.json)。生产不使用外部服务的 `latest` 标签。

发布流程按 [维护与发布](maintenance.md) 生成当前版本的 rollback manifest。已退役的 MyUrls 不属于当前运行时；对于 MyUrls，本仓库不提供已维护的镜像 digest 或 rollback manifest。历史短链迁移见 [运维](operations.md)。

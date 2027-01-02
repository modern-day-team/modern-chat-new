# 文档中心

> 本目录按「读者角色 + 主题域」分域。每篇文档只有一个权威范围；跨域引用请使用相对路径，避免复制正文。

## 按角色阅读

| 你是 | 建议顺序 |
|---|---|
| 第一次接触项目 | [架构总览](architecture/设计文档.md) → [本地启动](../README.md) → [接口契约](backend/后端需求规格.md) |
| 后端开发 | [设计文档](architecture/设计文档.md) → [后端需求规格](backend/后端需求规格.md) → [API 文档](backend/API文档.md) → [安全与迁移](backend/安全与迁移指南.md) |
| 前端开发 | [前端技术方案](frontend/前端技术方案.md) → [UI 设计方案](frontend/UI设计方案.md) → [接口契约](backend/后端需求规格.md) |
| 运维 / 部署 | [运维手册](ops/运维手册.md) → [安全与迁移](backend/安全与迁移指南.md) → [对象存储](backend/storage-providers.md)；要部署语音 / 视频通话服务器时再读 [语音视频通话服务器配置](ops/语音视频通话服务器配置.md) |
| 插件作者 | [插件开发](plugins/插件开发.md) → [插件分发与开发体验](collaboration/插件分发与开发体验.md) → [接口契约](backend/后端需求规格.md) |
| 外部客户端 / SSO | [客户端接入指南](ops/客户端接入指南.md) → [项目组架构与集成](architecture/项目组架构与集成.md) |
| 参与协作 | [Git 开发与提交规范](collaboration/Git开发与提交规范.md) → [代码审查技能](collaboration/代码审查技能.md) |

## 目录

### `architecture/` 架构与决策

| 文档 | 权威范围 |
|---|---|
| [设计文档](architecture/设计文档.md) | 系统架构、分层、数据模型、关键取舍、变更记录 |
| [ADR-0001 部署拓扑与消息投递](architecture/adr/0001-部署拓扑与消息投递.md) | 单实例拓扑与消息投递语义的架构决策（状态、理由、后果、重估条件） |
| [项目组架构与集成](architecture/项目组架构与集成.md) | 核心仓库与 Hub / mobile / desktop 的边界与协作 |
| [旧站迁移方案](architecture/旧站迁移方案.md) | 旧站字段与 HTTP 契约（历史口径，建表以 `server/migrations/` 为准） |
| [内容审计](architecture/content-audit.md) | 历史设计：图片内容审核接入（对应功能已下线，仅作设计记录保留） |

### `backend/` 后端契约与实现约束

| 文档 | 权威范围 |
|---|---|
| [后端需求规格](backend/后端需求规格.md) | **接口契约权威**；与设计文档冲突时以此为准 |
| [API 文档](backend/API文档.md) | 面向对接方的 REST / WS 视图 |
| [RESTful 规范](backend/RESTful规范.md) | 资源命名、方法、状态码、废弃策略与迁移表 |
| [安全与迁移指南](backend/安全与迁移指南.md) | 认证、附件鉴权、插件边界、迁移安全 |
| [对象存储](backend/storage-providers.md) | S3 兼容存储与 CDN 口径 |
| [邮件模板](backend/邮件模板.md) | SMTP 本地 HTML 模板；`email-templates/` 为实际模板文件 |

### `frontend/` 前端规范

| 文档 | 权威范围 |
|---|---|
| [前端技术方案](frontend/前端技术方案.md) | 技术栈、目录、状态机、性能与硬约束 |
| [UI 设计方案](frontend/UI设计方案.md) | 视觉令牌、组件规范、动效与暗色模式 |

### `ops/` 运维与接入

| 文档 | 权威范围 |
|---|---|
| [运维手册](ops/运维手册.md) | 部署、环境变量、备份、升级、FAQ |
| [预发行版](ops/预发行版.md) | 自动预发布流水线：触发路径、版本号与编号分配、安装更新与排障 |
| [语音视频通话服务器配置](ops/语音视频通话服务器配置.md) | TURN / SFU 部署、需要放行的端口、与主站共用密钥与后台填写方式 |
| [客户端接入指南](ops/客户端接入指南.md) | 桌面 / 移动 / SSO 客户端接入口径（含已读游标、E2EE、通话契约索引） |

### `plugins/` 插件

| 文档 | 权威范围 |
|---|---|
| [插件开发](plugins/插件开发.md) | 用户插件与 WASM 服务端插件的 ABI、权限与示例 |

### `collaboration/` 协作流程

| 文档 | 权威范围 |
|---|---|
| [Git 开发与提交规范](collaboration/Git开发与提交规范.md) | 分支、提交、PR、发版 |
| [代码审查技能](collaboration/代码审查技能.md) | 审查清单与分级 |
| [插件分发与开发体验](collaboration/插件分发与开发体验.md) | 插件市场、深链与开发体验草案 |

### `legal/` 法律文本

| 文档 | 权威范围 |
|---|---|
| [法律文本说明](legal/README.md) | 协议正文真源在 `web/src/content/legal.ts` |

### `changelog/` 历史版本归档

| 文档 | 权威范围 |
|---|---|
| [更新日志详细记录](changelog/README.md) | 已发布版本的完整变更记录（从 `CHANGELOG.md` 归档；仅仓库内维护，不镜像官网） |

## 维护规则

1. **先改真源**：接口变更先改 `backend/后端需求规格.md`，再改 `API文档.md` 与 `contracts/`。
2. **一处定义**：同一规则只在一篇文档展开，其余文档用链接引用，不复制正文。
3. **同步镜像**：修改后运行 `website/scripts/sync-docs.ps1`（Windows）或 `.sh`，不要手改 `website/public/content/docs/` 中文副本。
4. **英文镜像**：`website/public/content/docs/en/` 需人工同步；新增文档同时补中英文与 `DocsView.vue` 的 `DOCS` / `LINK_MAP`。
5. **检查**：CI 的 `docs-sync` 任务校验映射完整性、陈旧副本与路径引用。
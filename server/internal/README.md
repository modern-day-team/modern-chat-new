# 后端内部分层

> 目标：**传输（`api/<domain>`）→ 业务规则（`service`）→ 持久化（`store`）** 单向依赖；api 不直接跨域写 store，service 不依赖 Gin，store 不依赖 HTTP。

## 目录（214 个 Go 文件）

| 目录 | 行数级别 | 职责 | 依赖方向 |
|---|---|---|---|
| `api/<domain>/` | ~9k | HTTP 入参/出参、状态码映射、WS 通知副作用，按域拆包 | → service / store / httpx |
| `httpx/` | ~360 | 共享 HTTP 工具：fail/bind/parse/validate/notifier | 无业务依赖 |
| `service/` | ~11k | 业务规则内核、外部服务（邮件/存储/更新/迁移） | → store / model |
| `store/` | ~4.8k | GORM 查询与事务 | → model |
| `model/` | ~700 | GORM 模型与响应视图 | 无 |
| `middleware/` | ~1k | 鉴权、限流、维护、安全头 | → store / ws |
| `ws/` | ~3.4k | 64 分片 Hub、帧分发、成员缓存 | → store / model / service / middleware（与 api 同层，不得回指 api / router） |
| `router/` | ~800 | 路由注册与组合根装配 | → api / middleware / ws |
| `plugin/` `serverplugin/` | ~3k | 用户插件沙箱、WASM 服务端插件 | → service / store |
| `cluster/` `config/` `logx/` `metrics/` `textutil/` `version/` | ~1.5k | 平台能力 | 无业务依赖 |

## 传输层分域

| 领域 | Go 包 | 入口文件 |
|---|---|---|
| 认证 / 2FA / SSO / 扫码 / 会话 | `api/auth` | `auth.go` `auth_2fa.go` `sso.go` `session.go` |
| 用户资料 | `api/user` | `user.go` |
| 好友 / 会话 / 消息 / 群治理 / 拉黑 / 表情 / 群文件 | `api/chat` | `conversation.go` `conversation_create.go` `conversation_prefs.go` `members.go` `friend.go` `moderation.go` |
| 后台 / 运维 / 更新 / 邀请码 | `api/admin` | `admin.go`（类型/构造/审计）`admin_stats.go` `admin_users.go` `admin_plugins.go` `admin_announce.go` `admin_audits.go` `admin_settings.go` `admin_update.go` `admin_ownership.go` `ops.go` `invite.go` `admin_mail_template.go` |
| 插件 | `api/plugin` | `plugin.go` `server_plugin.go` |
| 上传 / 预签名 | `api/upload` | `upload.go` `upload_presign.go` |
| 站点 / 推送 / AI / 健康检查 | `api/site` | `site.go` `push.go` `ai.go` `health.go` |
| 旧站迁移 | `api/migrate` | `migrate.go` |

## 约束

1. **api 不写业务分支**：超过 3 行的规则判定应下沉 `service`，用哨兵错误 + `xxxFail` 映射状态码。
2. **service 不依赖 Gin**：不接收 `*gin.Context`；需要的基础设施（时钟、哈希、URL 归属）以参数/回调注入。
3. **副作用留在传输层**：WS 广播、审计、`slog` 由 api 在 service 成功后执行。
4. **store 不返回 HTTP 语义**：查询不到返回 `(nil, nil)`，哨兵错误由 service 翻译成中文业务错误。
5. **新增文件带域前缀**：`auth_*` / `admin_*` / `conversation_*` / `plugin_*` / `upload_*`，禁止再出现无前缀大文件。
6. **跨域复用走 `httpx`**：不要在 api 包之间互相导入；共享的解析、校验、响应工具放 `httpx`。
7. **分层护栏**：`node scripts/check-layers-server.mjs`（CI `repo` job 与 pre-push 常跑组）校验 Go 包依赖：api 域间互导、service 依赖 Gin / 传输层、store 依赖业务层或 `net/http` / Gin、model 依赖其它 internal 包、httpx 依赖业务层、ws / middleware 依赖 api / router、平台能力包依赖业务层均会失败；测试文件不参与校验，`router` 为组合根不设限。

## 已完成 / 下一步

- **已完成**：`handler` 单包已按域拆为 `api/auth|admin|chat|plugin|upload|site|user|migrate`，共享工具收口到 `httpx`；域包 `compat.go` 兼容层已全部删除，调用点直接使用 `httpx.Xxx`；REST/WS 契约与状态码未变。
- **下一步**：`service` 仍按域平铺（50 文件），继续按「消费方窄接口 + 组合根注入 + stub 单测」逐域收敛；优先 `admin_settings`、`announce`、`auth` 剩余规则。
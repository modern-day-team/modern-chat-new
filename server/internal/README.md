# 后端内部分层

> 目标：**传输（handler）→ 业务规则（service）→ 持久化（store）** 单向依赖；handler 不直接跨域写 store，service 不依赖 Gin，store 不依赖 HTTP。

## 现状（206 个 Go 文件）

| 目录 | 行数级别 | 职责 | 依赖方向 |
|---|---|---|---|
| `handler/` | ~9k | HTTP 入参/出参、状态码映射、WS 通知副作用 | → service / store |
| `service/` | ~11k | 业务规则内核、外部服务（邮件/存储/更新/迁移） | → store / model |
| `store/` | ~4.8k | GORM 查询与事务 | → model |
| `model/` | ~700 | GORM 模型与响应视图 | 无 |
| `middleware/` | ~1k | 鉴权、限流、维护、安全头 | → store / ws |
| `ws/` | ~3.4k | 64 分片 Hub、帧分发、成员缓存 | → store / model |
| `router/` | ~800 | 路由注册与组合根装配 | → handler / middleware / ws |
| `plugin/` `serverplugin/` | ~3k | 用户插件沙箱、WASM 服务端插件 | → service / store |
| `cluster/` `config/` `logx/` `metrics/` `textutil/` `version/` | ~1.5k | 平台能力 | 无业务依赖 |

## 领域边界

| 领域 | handler 文件 | service 内核 | store |
|---|---|---|---|
| 认证 / 2FA / SSO / 扫码 / 迁移 | `auth*.go` `sso.go` `migrate.go` | `totp.go` `session.go` `migrate*.go` | `user.go` `session.go` `ownership.go` |
| 用户资料 / 好友 / 拉黑 | `user.go` `friend.go` `moderation.go` | `friend.go` | `user.go` `friend.go` |
| 会话 / 消息 / 群治理 | `conversation*.go` `invite.go` `sticker.go` `file.go` | `conversation.go` `groupmoderation.go` `favorite.go` `invite.go` | `conversation.go` `message.go` |
| 后台 / 运维 / 更新 | `admin*.go` `ops.go` | `useradmin.go` `backup.go` `updater*.go` `sourcewatch.go` | `user.go` `setting.go` |
| 插件 | `plugin*.go` `server_plugin.go` | `mail_template.go` | `plugin*.go` `server_plugin.go` |
| 上传 / 存储 | `upload*.go` | `storage.go` `presign.go` `image_webp.go` | — |
| 站点 / 推送 / AI | `site.go` `health.go` `client.go` `push.go` `ai.go` | `push.go` | `push.go` |

## 约束

1. **handler 不写业务分支**：超过 3 行的规则判定应下沉 `service`，用哨兵错误 + `xxxFail` 映射状态码。
2. **service 不依赖 Gin**：不接收 `*gin.Context`；需要的基础设施（时钟、哈希、URL 归属）以参数/回调注入。
3. **副作用留在传输层**：WS 广播、审计、`slog` 由 handler 在 service 成功后执行。
4. **store 不返回 HTTP 语义**：查询不到返回 `(nil, nil)`，哨兵错误由 service 翻译成中文业务错误。
5. **新增文件带域前缀**：`auth_*` / `admin_*` / `conversation_*` / `plugin_*` / `upload_*`，禁止再出现无前缀大文件。

## 下一步（Phase 2）

`handler` 目前只被 `router` 引用，具备按域拆包条件：

```
internal/api/
  auth/  admin/  chat/  plugin/  upload/  site/  user/
internal/httpx/   # fail/bind/parse/validate/notifier 共享
```

拆分时保持 REST/WS 契约不变，逐域迁移、每域一个 PR，CI 全绿后再进入下一域。
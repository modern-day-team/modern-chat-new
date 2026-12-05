# RESTful API 规范

> 适用范围：所有 `/api/*` HTTP 接口。目标是用**资源 + 标准方法**表达状态变化，动作端点只作为兼容层短期保留。
> 权威接口字段仍以 [后端需求规格](后端需求规格.md) 为准；本文约束**命名、方法、状态码与废弃策略**。

## 1. 基本约定

| 项 | 约定 |
|---|---|
| 资源名 | 小写复数：`users`、`invites`、`plugins`、`announcements`、`password-resets` |
| 层级 | 子资源用路径表达：`/admin/users/{id}/ban`、`/admin/plugins/{name}/installations` |
| 方法 | `GET` 查询、`POST` 创建、`PUT` 全量替换/幂等设置、`PATCH` 部分更新、`DELETE` 删除 |
| 幂等 | `GET` / `PUT` / `DELETE` 必须幂等；`POST` 创建允许非幂等（用 `Idempotency-Key` 或天然唯一键） |
| 状态码 | 200 查询/更新成功；201 创建成功（可带 `Location`）；204 删除成功；400 参数；401 未登录；403 越权；404 不存在；409 冲突；422 业务规则不满足；429 限流；500 未预期 |
| 错误体 | 统一 `{"error":"中文消息"}`，不把底层错误文本回显给客户端 |
| 分页 | `?page=&pageSize=`，响应 `{items|users|plugins|audits, total, page, pageSize}`；上限 100 |
| 过滤 | 查询参数表达：`?role=&status=&kw=`，不新增动作路径 |
| 时间 | RFC3339；可空字段用 `null` |
| 兼容 | 新端点先加、旧端点标记 deprecated；至少保留一个 MINOR 周期，破坏性下线走 `GET /api/client/version` 协商 |

## 2. 已迁移的后台资源

| 资源操作 | 规范端点（新） | 旧端点（deprecated） |
|---|---|---|
| 部分更新用户资料 | `PATCH /api/admin/users/{id}` `{nickname?,email?}` | `PUT /api/admin/users/{id}` |
| 设置封禁 | `PUT /api/admin/users/{id}/ban` `{days,reason?}` | `POST /api/admin/users/{id}/ban` |
| 解除封禁 | `DELETE /api/admin/users/{id}/ban` | `POST /api/admin/users/{id}/unban` |
| 设置角色 | `PUT /api/admin/users/{id}/role` `{role:"admin"\|"user"}` | `POST /api/admin/users/{id}/role` |
| 断开用户全部会话 | `DELETE /api/admin/users/{id}/sessions` | `POST /api/admin/users/{id}/kick` |
| 创建密码重置 | `POST /api/admin/users/{id}/password-resets` | `POST /api/admin/users/{id}/reset-password` |
| 全局启停插件 | `PATCH /api/admin/plugins/{name}` `{disabled}` | `POST /api/admin/plugins/global-disable` |
| 清除插件安装记录 | `DELETE /api/admin/plugins/{name}/installations` `{userId?}` | `POST /api/admin/plugins/purge` |
| 启停邀请码 | `PATCH /api/admin/invites/{id}` `{disabled}` | `POST /api/admin/invites/{id}/disable` |
| 发布全站公告 | `POST /api/admin/announcements` `{content}` | `POST /api/admin/announce` |
| 批量拉人入群 | `POST /api/conversations/{id}/members` `{userIds}` | `POST /api/conversations/{id}/invite` |
| 加入群 / 拉单个好友 | `PUT /api/conversations/{id}/members/{userId}` | `POST /api/conversations/{id}/join`、`invite` |
| 退群 / 踢人 | `DELETE /api/conversations/{id}/members/{userId}` | `POST /api/conversations/{id}/leave`、`kick` |
| 改成员角色 / 禁言 | `PATCH /api/conversations/{id}/members/{userId}` `{admin?}` \| `{minutes?}` | `POST /api/conversations/{id}/admin`、`mute` |
| 转让群主 | `PUT /api/conversations/{id}/owner` `{userId}` | `POST /api/conversations/{id}/transfer` |
| 创建邀请链接 | `POST /api/conversations/{id}/invite-links` | `POST /api/conversations/{id}/invite-link` |
| 清理孤儿附件 | `DELETE /api/admin/storage/orphans?dryRun=` | `POST /api/admin/storage/gc` |
| 创建更新任务 | `POST /api/admin/update-jobs` `{mode}` | `POST /api/admin/update/start` |
| 实时源码更新设置 | `PUT\|DELETE /api/admin/update/watch` `{password?}` | `POST /api/admin/update/watch/enable|disable` |
| 自动更新设置 | `PUT\|DELETE /api/admin/update/auto` `{password?}` | `POST /api/admin/update/auto/enable|disable` |
| 更新方式偏好 | `PATCH /api/admin/update-settings` `{mode}` | `POST /api/admin/update/mode` |
| 列出站长转让 | `GET /api/admin/ownership-transfers` | `GET /api/admin/ownership/pending` |
| 发起站长转让 | `POST /api/admin/ownership-transfers` `{toUserId}` | `POST /api/admin/ownership/transfer` |
| 接受/拒绝/撤回转让 | `PATCH /api/admin/ownership-transfers/{id}` `{status:"accepted"\|"rejected"\|"cancelled"}` | `POST /api/admin/ownership/respond`、`cancel` |
| 转让候选管理员 | `GET /api/admin/ownership-transfers/staff` | `GET /api/admin/ownership/staff` |
| 全员禁言 | `PUT /api/conversations/{id}/mute-all` `{muted}` | `POST /api/conversations/{id}/mute-all` |
| 已读游标 | `PUT /api/conversations/{id}/read-cursor` `{upToId}` | `POST /api/conversations/{id}/read` |
| 清空我的记录 | `DELETE /api/conversations/{id}/messages?upToId=` | `POST /api/conversations/{id}/clear` |
| 撤销邀请链接 | `DELETE /api/conversations/{id}/invite-links/{token}` | 无（新增） |
| 收藏消息 | `PUT /api/messages/{id}/favorite` | `POST /api/messages/{id}/favorite` |

行为、权限、错误文案与响应字段与旧端点一致；新端点只改变“方法 + 路径”语义。

## 3. 语义说明

- **封禁是用户的子资源**：`PUT` 设置封禁状态（`days=0` 永久），`DELETE` 清除；重复 `PUT`/`DELETE` 结果一致。
- **角色是用户的子资源**：`PUT` 为全量替换；仅站长可调用，且不能改自己/站长。
- **会话不是用户资料**：`DELETE .../sessions` 只断开连接，不改变封禁与角色。
- **密码重置是资源创建**：`POST .../password-resets` 每次生成一个新密码并返回 `{newPassword}`；不设计为 `PUT password`，避免把明文密码放进可缓存的替换语义。
- **插件名是路径参数**：`{name}` 只允许 1-30 字符；安装记录是插件的子资源。
- **公告是资源创建**：`POST /admin/announcements` 写入系统会话；旧 `/announce` 只是别名。
- **群成员是会话的子资源**：`PUT/DELETE/PATCH /conversations/{id}/members/{userId}` 分别表达加入/移除/改属性；目标为自己时 `PUT` 是入群、`DELETE` 是退群，目标为他人时走邀请/踢人权限。批量拉人仍用集合 `POST .../members`。
- **群主是子资源**：`PUT /conversations/{id}/owner` 全量替换群主，等价于旧 `transfer`。
- **更新任务是资源**：`POST /admin/update-jobs` 创建一次任务；`/update/start` 保留为别名。实时源码 / 自动更新是布尔设置，用 `PUT` 开启、`DELETE` 关闭。
- **站长转让是工作流资源**：`POST` 创建、`GET` 查待处理、`PATCH {status}` 接受/拒绝/撤回；`staff` 是候选管理员的只读子集合。
- **清空聊天记录是消息集合删除**：`DELETE /conversations/{id}/messages?upToId=` 只设个人水位，不删消息本体；`upToId` 缺省=清到最新。
- **邀请链接撤销是子资源删除**：`DELETE /conversations/{id}/invite-links/{token}` 只标记 `revoked`，保留审计线索；仅创建者或群主/管理员可操作。
- **收藏是消息的子资源**：`PUT /messages/{id}/favorite` 幂等收藏，`DELETE` 取消；旧 `POST` 保留为别名。

## 4. 不应改成 RESTful 的例外

| 端点 | 原因 |
|---|---|
| `POST /api/auth/login` / `register` / `forgot` / `reset` | 认证动作不是资源 CRUD；业界普遍保留动作路径 |
| `POST /api/auth/2fa/verify` / `email-code` | 一次性票据校验，无稳定资源标识 |
| `POST /api/auth/sso/exchange` / `qr/status` | 票据交换/轮询，生命周期由票据而非资源 ID 表达 |
| `GET /api/ws` | 长连接升级，不是资源 |
| `POST /api/plugins/{id}/...` 插件运行时接口 | 由插件 manifest 定义，属于插件 ABI，不随主站 REST 规范变动 |
| 服务器插件动态接口 `/api/ext/...` | 同上，由插件声明 |

## 5. 新增接口检查清单

1. 路径是否为**名词复数**？是否有动词（`/ban` 作为子资源名词可接受，`/doBan` 不可）？
2. 方法是否匹配语义？更新用 `PATCH`/`PUT`，删除用 `DELETE`，不要用 `POST /xxx/delete`。
3. 是否幂等？重复调用是否产生重复资源或副作用？
4. 状态码是否准确？创建 201、删除 204、冲突 409、业务规则 422。
5. 是否保留旧端点并标注 deprecated？是否更新 `docs/backend/后端需求规格.md`、`API文档.md` 与契约？
6. 是否有路由存在性测试或 handler 单测？

## 6. 后续批次

- 插件运行时数据：`/api/plugins/{id}/...` 由插件 manifest 定义，保持 ABI。
- 每批保持旧端点别名，直至客户端 `minVersion` 提升。
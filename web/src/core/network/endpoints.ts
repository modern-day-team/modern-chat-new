import { ApiError, http, rawFetch } from './http'
import type {
  AdminGroupDetail,
  AdminGroupListResp,
  AdminGroupMessagesResp,
  Agent,
  AgentAudit,
  AgentBrief,
  AgentRun,
  AgentRunEvent,
  AgentWorkflow,
  AuthPayload,
  Conversation,
  ConversationMember,
  FavoriteItem,
  FriendItem,
  FriendOutgoingItem,
  FriendRequestItem,
  LoginResult,
  Message,
  Plugin,
  SearchHit,
  TwofaEnableResult,
  TwofaStatus,
  UIDescNode,
  User,
  UserSession,
} from '@/types/proto'

// 供业务模块复用的登录/两步验证类型（与 proto.ts 同源）
export type { LoginResult, TwofaStatus, TwofaEnableResult } from '@/types/proto'

// ===== 认证（§6 auth） =====

export const authApi = {
  register: (body: {
    username: string
    password: string
    nickname: string
    /** 站点开启「注册需邀请码」时必填 */
    inviteCode?: string
    /** 站点开启「注册需邮箱验证」时必填 */
    email?: string
    /** 邮件里的 6 位验证码 */
    emailCode?: string
  }) => http.post<AuthPayload>('/auth/register', body),
  login: (body: { username: string; password: string }) =>
    http.post<LoginResult>('/auth/login', body),
  /**
   * 旧站迁移自动登录：旧站带一次性 {token, key} 跳转过来，换本站 JWT。
   * token/key 一次性、有时效，失败即失效（前端提示用原密码登录）。
   */
  migrateLogin: (body: { token: string; key: string }) =>
    // 公开接口：旧票据换会话与当前登录态无关，不带 Authorization、401 也不跳登录页。
    // 开启 2FA 时返回 {twofa:true,ticket,method}，需再走 twofaVerify。
    http.post<LoginResult>('/auth/migrate-login', body, { skipAuth: true }),
  /** 统一登录是否启用（免鉴权）：登录页据此展示「统一登录」入口 */
  ssoStatus: () => http.get<{ enabled: boolean }>('/auth/sso/status'),
  /**
   * 统一登录：聚合登录中心回调页带一次性 ticket 跳过来，换本站 JWT。
   * 票据 5 分钟有效且只能用一次，失败即失效（回登录页重新发起）。
   */
  ssoExchange: (body: { ticket: string }) =>
    // 公开接口：票据本身就是凭据，不带 Authorization、401 也不跳登录页。
    // 开启 2FA 的账号会返回 {twofa:true,ticket,method}，需再走 twofaVerify。
    http.post<LoginResult>('/auth/sso/exchange', body, { skipAuth: true }),
  /**
   * 扫码登录：桌面端生成一次性会话（免鉴权），把返回 token 渲染成二维码。
   * 会话 5 分钟有效，过期需重新生成。
   */
  qrStart: () =>
    http.post<{ token: string; expiresAt: string }>('/auth/qr/start', {}, { skipAuth: true }),
  /**
   * 扫码登录：桌面端轮询结果（免鉴权）。confirmed 时 token/user 一次性下发——
   * 首个成功轮询取走登录态，重试只会拿到 expired。
   */
  qrStatus: (token: string) =>
    http.post<
      | { status: 'pending' | 'expired' }
      | { status: 'confirmed'; twofa?: false; token: string; user: User }
      | { status: 'confirmed'; twofa: true; ticket: string; method: '' | 'app' | 'email' }
    >('/auth/qr/status', { token }, { skipAuth: true }),
  /** 扫码登录：手机端（已登录）确认授权桌面登录；二维码无效/过期→400 */
  qrConfirm: (token: string) => http.post<{ ok: true }>('/auth/qr/confirm', { token }),

  /** 两步验证：登录第二因子校验（免鉴权，靠登录返回的票据；每票据最多试 5 次） */
  twofaVerify: (ticket: string, code: string) =>
    http.post<AuthPayload>('/auth/2fa/verify', { ticket, code }, { skipAuth: true }),
  /** 两步验证：登录期向本人邮箱发送验证码（免鉴权，靠票据；60s 冷却） */
  twofaEmailCodeForLogin: (ticket: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>(
      '/auth/2fa/email-code',
      { ticket },
      { skipAuth: true },
    ),

  /** 两步验证：本人状态（设置页） */
  twofaStatus: () => http.get<TwofaStatus>('/me/2fa'),
  /** 两步验证：生成 TOTP 密钥与 otpauth URL（前端本地渲染二维码） */
  twofaTotpSetup: () => http.post<{ secret: string; otpauthUrl: string }>('/me/2fa/totp/setup'),
  /** 两步验证：校验 6 位码后开启验证器应用方式，返回一次性恢复码 */
  twofaTotpEnable: (code: string, password: string) =>
    http.post<TwofaEnableResult>('/me/2fa/totp/enable', { code, password }),
  /** 两步验证：向本人邮箱发送开启用验证码（60s 冷却） */
  twofaEmailCode: () => http.post<{ ok: true; cooldownSeconds: number }>('/me/2fa/email/code'),
  /** 两步验证：校验邮箱验证码后开启邮箱方式，返回一次性恢复码 */
  twofaEmailEnable: (code: string, password: string) =>
    http.post<TwofaEnableResult>('/me/2fa/email/enable', { code, password }),
  /** 两步验证：关闭（需密码再认证，恢复码与密钥一并清除） */
  twofaDisable: (password: string) => http.post<{ ok: true }>('/me/2fa/disable', { password }),
  /** 发送注册验证码；返回剩余冷却秒数（冷却期内重复调用也返回 200） */
  emailCode: (email: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>('/auth/email-code', { email }),
  forgot: (body: { email: string }) => http.post<{ ok: true }>('/auth/forgot', body),
  reset: (body: { token: string; newPassword: string }) =>
    http.post<{ ok: true }>('/auth/reset', { token: body.token, newPassword: body.newPassword }),
  me: () => http.get<User>('/me'),
  /** 退出所有设备：后端 token_version+1，所有旧 JWT 失效 */
  logoutOthers: () => http.post<{ ok: true }>('/me/logout-others'),
  /** 登录会话列表（设置页展示各端设备） */
  sessions: () => http.get<{ sessions: UserSession[] }>('/me/sessions'),
  /** 退出指定设备：该 token 立即失效并踢掉其 WS */
  revokeSession: (id: number) => http.delete<{ ok: true }>(`/me/sessions/${id}`),
  updateMe: (body: {
    nickname?: string
    email?: string
    avatar?: string
    /** 同头像的 64×64 缩略图，列表接口只读它 */
    avatarThumb?: string
    /** 换绑邮箱时必填：发到新邮箱的验证码 */
    emailCode?: string
  }) => http.patch<User>('/me', body),
  /** 换绑邮箱：向新邮箱发验证码 */
  emailChangeCode: (email: string) =>
    http.post<{ ok: true; cooldownSeconds: number }>('/me/email-code', { email }),
}

// ===== 用户搜索 =====

export const userApi = {
  search: (kw: string) => http.get<User[]>('/users/search', { kw }),
  /** 查询我是否拉黑了该用户 */
  blockStatus: (userId: number) => http.get<{ blocked: boolean }>(`/users/${userId}/block`),
  block: (userId: number) => http.post<{ ok: true }>(`/users/${userId}/block`),
  unblock: (userId: number) => http.delete<{ ok: true }>(`/users/${userId}/block`),
}

// ===== 好友 =====

export const friendApi = {
  list: () => http.get<FriendItem[]>('/friends'),
  requests: () => http.get<FriendRequestItem[]>('/friends/requests'),
  outgoing: () => http.get<FriendOutgoingItem[]>('/friends/outgoing'),
  apply: (toUsername: string) => http.post<{ ok: true }>('/friends/apply', { toUsername }),
  handle: (requestId: number, accept: boolean) =>
    http.post<{ ok: true }>('/friends/handle', { requestId, accept }),
  withdraw: (requestId: number) => http.post<{ ok: true }>('/friends/withdraw', { requestId }),
  remove: (friendId: number) => http.delete<{ ok: true }>(`/friends/${friendId}`),
}

// ===== 会话 / 消息 =====

export interface MessagesPage {
  messages: Message[]
  /** 是否还有更早消息 */
  hasMore: boolean
}

/** 个人表情库：表情文件走 upload(kind=sticker)，这里只维护收藏关系 */
export const stickerApi = {
  list: () => http.get<Sticker[]>('/stickers'),
  add: (url: string) => http.post<Sticker>('/stickers', { url }),
  remove: (id: number) => http.delete<{ ok: true }>(`/stickers/${id}`),
}

export interface Sticker {
  id: number
  url: string
  createdAt: string
}

/** 群文件（文件本体在存储里，这里只是目录项） */
export interface ConversationFile {
  id: number
  conversationId: number
  uploaderId: number
  uploaderName: string
  name: string
  url: string
  size: number
  createdAt: string
}

/** 图片 / 语音 / 视频上传：先传文件拿到 URL，再发消息（消息里只存 URL） */
export const mediaApi = {
  upload: (
    kind: 'image' | 'audio' | 'sticker' | 'file' | 'video',
    file: Blob,
    filename = 'file',
  ) => {
    const form = new FormData()
    form.append('file', file, filename)
    return http.upload<{ url: string; size: number; kind: string }>(`/upload?kind=${kind}`, form)
  },
}

/** 直传确认：PUT 预签名不绑定长度，由服务端 HEAD 校验大小/类型并清理超限对象（需登录）。 */
export const uploadApi = {
  /** 服务端代查对象存储大小（只接受本站存储的 URL）；浏览器 HEAD 受对象存储 CORS 限制时使用。 */
  meta: (url: string, signal?: AbortSignal) =>
    http.getAbortable<{ size: number }>('/upload/meta', { url }, signal),
  confirm: (body: { kind: string; key: string; size: number }) =>
    http.post<{ ok: boolean; url: string; size: number; contentType?: string }>(
      '/upload/confirm',
      body,
    ),
}

export const convApi = {
  list: () => http.get<Conversation[]>('/conversations'),
  searchGroups: (kw: string) => http.get<Conversation[]>('/conversations/search', { kw }),
  createSingle: (toUserId: number) =>
    http.post<Conversation>('/conversations/single', { toUserId }),
  createGroup: (name: string) => http.post<Conversation>('/conversations/group', { name }),
  messages: (convId: number, beforeId?: number, limit = 30) =>
    http.get<MessagesPage>(`/conversations/${convId}/messages`, { beforeId, limit }),
  /** 离线/断线增量补齐：返回 afterId 之后的消息（升序） */
  messagesAfter: (convId: number, afterId: number, limit = 100) =>
    http.get<MessagesPage>(`/conversations/${convId}/messages`, { afterId, limit }),
  members: (convId: number) => http.get<ConversationMember[]>(`/conversations/${convId}/members`),
  join: (convId: number) => http.post<{ ok: true }>(`/conversations/${convId}/join`),
  /** 拉人入群：只能邀请自己的好友，已入群的人会被忽略 */
  invite: (convId: number, userIds: number[]) =>
    http.post<{ ok: true; added: number }>(`/conversations/${convId}/invite`, { userIds }),
  /** 生成群邀请链接（expiresDays=0 表示永久有效） */
  createInviteLink: (convId: number, expiresDays = 7) =>
    http.post<{ token: string; path: string; expiresAt?: string }>(
      `/conversations/${convId}/invite-link`,
      { expiresDays },
    ),
  leave: (convId: number) => http.post<{ ok: true }>(`/conversations/${convId}/leave`),
  read: (convId: number, upToId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/read`, { upToId }),
  rename: (convId: number, name: string) =>
    http.patch<{ ok: true }>(`/conversations/${convId}`, { name }),
  /** 修改群头像；空串恢复默认头像 */
  setAvatar: (convId: number, avatar: string) =>
    http.put<{ ok: true }>(`/conversations/${convId}/avatar`, { avatar }),
  /** 群文件列表 / 记账 / 删除（文件本体走 upload(kind=file)） */
  files: (convId: number) => http.get<ConversationFile[]>(`/conversations/${convId}/files`),
  addFile: (convId: number, f: { name: string; url: string; size: number }) =>
    http.post<ConversationFile>(`/conversations/${convId}/files`, f),
  removeFile: (id: number) => http.delete<{ ok: true }>(`/files/${id}`),

  /** 群公告（仅群主）；空串表示撤销 */
  setAnnouncement: (convId: number, content: string) =>
    http.put<{ ok: true }>(`/conversations/${convId}/announcement`, { content }),

  /** 会话个人设置（置顶 / 免打扰）：不传的字段表示不修改 */
  setPrefs: (convId: number, prefs: { pinned?: boolean; muted?: boolean; archived?: boolean }) =>
    http.patch<{ ok: true; pinned: boolean; muted: boolean; archived: boolean }>(
      `/conversations/${convId}/prefs`,
      prefs,
    ),
  /** 从自己的会话列表移除（不退出群、不删除消息） */
  remove: (convId: number) => http.delete<{ ok: true }>(`/conversations/${convId}`),
  /** 清空我在该会话的聊天记录 */
  clear: (convId: number, upToId?: number) =>
    http.post<{ ok: true; clearedBeforeId: number }>(`/conversations/${convId}/clear`, { upToId }),
  /** 群全员禁言开关 */
  setMuteAll: (convId: number, muted: boolean) =>
    http.post<{ ok: true }>(`/conversations/${convId}/mute-all`, { muted }),
  kick: (convId: number, userId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/kick`, { userId }),
  /** 群主设置 / 取消管理员 */
  setAdmin: (convId: number, userId: number, admin: boolean) =>
    http.post<{ ok: true }>(`/conversations/${convId}/admin`, { userId, admin }),
  /** 禁言 / 解除禁言（minutes=0） */
  mute: (convId: number, userId: number, minutes: number) =>
    http.post<{ ok: true; mutedUntil?: string }>(`/conversations/${convId}/mute`, {
      userId,
      minutes,
    }),
  transfer: (convId: number, userId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/transfer`, { userId }),
  /** 仅自己删除：只从当前账号的聊天记录移除，对方仍可见 */
  deleteMessage: (convId: number, messageId: number) =>
    http.delete<{ ok: true }>(`/conversations/${convId}/messages/${messageId}`),
}

// ===== Web Push =====

export const pushApi = {
  /** 是否启用 + VAPID 公钥 */
  key: () => http.get<{ enabled: boolean; key: string }>('/push/key'),
  subscribe: (s: { endpoint: string; p256dh: string; auth: string }) =>
    http.post<{ ok: true }>('/push/subscribe', s),
  unsubscribe: (endpoint: string) =>
    http.delete<{ ok: true }>(`/push/subscribe?endpoint=${encodeURIComponent(endpoint)}`),
}

/** 群邀请链接（免登录可查群信息，加入需要登录） */
export interface InviteInfo {
  convId: number
  name: string | null
  avatar: string
  memberCount: number
}

export const inviteApi = {
  info: (token: string) => http.get<InviteInfo>(`/invite/${token}`),
  join: (token: string) =>
    http.post<{ ok: true; convId: number; alreadyMember?: boolean }>(`/invite/${token}/join`),
}

// ===== 消息搜索 =====

/** ===== 端到端加密：公钥/备份、会话密钥封装、开关、GC 保护集 ===== */
export const e2eeApi = {
  putIdentity: (publicKey: string, backup: string) =>
    http.put<{ ok: true }>('/e2ee/identity', { publicKey, backup }),
  getIdentity: () =>
    http.get<{ backup: string; publicKey: string; registered: boolean }>('/e2ee/identity'),
  getIdentities: (userIds: number[]) =>
    http.get<{ identities: Record<string, string> }>(
      `/e2ee/identities?userIds=${userIds.join(',')}`,
    ),
  getConvKey: (convId: number) =>
    http.get<{
      enabled: boolean
      found: boolean
      fromPublicKey?: string
      wrappedKey?: string
      key?: string
      keyId?: number
      keys?: Array<{ keyId: number; key: string }>
    }>(`/e2ee/conversations/${convId}/key`),
  rotateConvKey: (convId: number) =>
    http.post<{ ok: true; keyId: number }>(`/e2ee/conversations/${convId}/rotate`),
  putConvKeys: (
    convId: number,
    fromPublicKey: string,
    keys: { toUserId: number; wrappedKey: string }[],
  ) => http.put<{ ok: true }>(`/e2ee/conversations/${convId}/keys`, { fromPublicKey, keys }),
  setEnabled: (convId: number, enabled: boolean) =>
    http.put<{ ok: true; enabled: boolean }>(`/e2ee/conversations/${convId}`, { enabled }),
  addProtectedURLs: (convId: number, urls: string[]) =>
    http.put<{ ok: true }>(`/e2ee/conversations/${convId}/protected-urls`, { urls }),
}

export const searchApi = {
  /** convId 省略时为全局搜索；只返回当前用户已加入的会话 */
  messages: (kw: string, convId?: number, limit = 30) =>
    http.get<SearchHit[]>('/search/messages', { kw, convId, limit }),
}

// ===== 收藏 =====

export const favoriteApi = {
  // 显式要 200（服务端上限）：默认 100 时，收藏超过 100 条后老消息的
  // isFavorited 会恒为 false，右键菜单显示「收藏」其实早已收藏过
  list: (limit = 200) => http.get<FavoriteItem[]>('/favorites', { limit }),
  add: (messageId: number) => http.post<{ ok: true }>(`/messages/${messageId}/favorite`),
  remove: (messageId: number) => http.delete<{ ok: true }>(`/messages/${messageId}/favorite`),
}

// ===== 治理（举报 / 管理员删除违规消息） =====

export const moderationApi = {
  /** 举报消息：同一人对同一条消息只能举报一次（重复提交返回 duplicate=true） */
  report: (messageId: number, reason: string) =>
    http.post<{ ok: true; duplicate?: boolean }>(`/messages/${messageId}/report`, { reason }),
  /** 管理员删除违规消息：站点管理员或群主/管理员可用 */
  adminDelete: (messageId: number) =>
    http.post<{ ok: true; duplicate?: boolean }>(`/messages/${messageId}/admin-delete`),
}

// ===== Agent 运行时（P0） =====

export interface AgentCreateInput {
  name: string
  model?: string
  systemPrompt?: string
  avatarColor?: string
  ratePerMin?: number
  dailyLimit?: number
  maxTokens?: number
}

export type AgentUpdateInput = Partial<AgentCreateInput> & { enabled?: boolean }

/** Agent 路径集中拼接，避免调用处重复写模板串 */
const agentPath = (id: number) => `/agents/${id}`
const convAgentPath = (convId: number, agentId: number) =>
  `/conversations/${convId}/agents/${agentId}`

export const agentApi = {
  list: () => http.get<Agent[]>('/agents'),
  create: (body: AgentCreateInput) => http.post<Agent>('/agents', body),
  get: (id: number) => http.get<Agent>(agentPath(id)),
  update: (id: number, body: AgentUpdateInput) => http.patch<Agent>(agentPath(id), body),
  remove: (id: number) => http.delete<{ ok: true }>(agentPath(id)),
  audits: (id: number, limit = 50) =>
    http.get<{ audits: AgentAudit[] }>(`/agents/${id}/audits`, { limit }),
  verifyAudits: (id: number) =>
    http.get<{ ok: boolean; count: number; brokenAt?: number }>(`/agents/${id}/audits/verify`),
  convAgents: (convId: number) => http.get<AgentBrief[]>(`/conversations/${convId}/agents`),
  bind: (convId: number, agentId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/agents`, { agentId }),
  unbind: (convId: number, agentId: number) =>
    http.delete<{ ok: true }>(convAgentPath(convId, agentId)),
  runs: (convId: number, limit = 20) =>
    http.get<AgentRun[]>(`/conversations/${convId}/agent-runs`, { limit }),
  run: (convId: number, runId: number, afterSeq = 0) =>
    http.get<{ run: AgentRun; events: AgentRunEvent[] }>(
      `/conversations/${convId}/agent-runs/${runId}`,
      { afterSeq },
    ),
}

export interface AgentWorkflowInput {
  name: string
  agentId: number
  convId: number
  prompt: string
  intervalMinutes: number
  enabled?: boolean
}

/** 定时任务路径集中拼接，避免调用处重复写模板串 */
const workflowPath = (id: number) => `/agent-workflows/${id}`

export const workflowApi = {
  list: (convId?: number) =>
    http.get<AgentWorkflow[]>('/agent-workflows', convId ? { convId } : undefined),
  create: (body: AgentWorkflowInput) => http.post<AgentWorkflow>('/agent-workflows', body),
  update: (
    id: number,
    body: { name?: string; prompt?: string; intervalMinutes?: number; enabled?: boolean },
  ) => http.patch<AgentWorkflow>(workflowPath(id), body),
  remove: (id: number) => http.delete<{ ok: true }>(workflowPath(id)),
}

// ===== 插件 =====

export const pluginApi = {
  list: () => http.get<Plugin[]>('/plugins'),
  active: () => http.get<Plugin[]>('/plugins/active'),
  /** 下发插件 JS 代码（文本） */
  code: async (id: number): Promise<string> => {
    const res = await rawFetch(`/api/plugins/${id}/code`)
    if (!res.ok) return ''
    return res.text()
  },
  upload: (file: File) => {
    // .ts / .mts 交给服务端用 esbuild 转译；其余按 JS 原样入库
    const lang = /\.m?ts$/i.test(file.name) ? 'ts' : 'js'
    return rawFetch(
      `/api/plugins/upload?lang=${lang}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/octet-stream' },
        body: file,
      },
      // 插件包可能较大：给上传留更长的超时，但仍要能超时退出
      60_000,
    ).then(async (res) => {
      const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
      if (!res.ok)
        throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '上传失败')
      return {
        plugin: data as unknown as Plugin,
        updated: res.headers.get('X-Plugin-Updated') === 'true',
        // 升级覆盖了权限 / 域名白名单：旧授权不能默认延续到新代码（见 PluginDrawer）
        permsChanged: res.headers.get('X-Plugin-Perms-Changed') === 'true',
        // 升级时服务端带回的旧版本号：确认框展示「版本过渡」，降级时额外警告
        oldVersion: res.headers.get('X-Plugin-Old-Version') || undefined,
      }
    })
  },
  /** URL 安装 / 升级（同名覆盖由服务端处理，updated / permsChanged 由响应头标记） */
  fromUrl: (url: string) =>
    rawFetch('/api/plugins/from-url', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    }).then(async (res) => {
      const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
      if (!res.ok)
        throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '安装失败')
      return {
        plugin: data as unknown as Plugin,
        updated: res.headers.get('X-Plugin-Updated') === 'true',
        permsChanged: res.headers.get('X-Plugin-Perms-Changed') === 'true',
        oldVersion: res.headers.get('X-Plugin-Old-Version') || undefined,
      }
    }),
  setEnabled: (id: number, enabled: boolean) => http.patch<Plugin>(`/plugins/${id}`, { enabled }),
  remove: (id: number) => http.delete<{ ok: true }>(`/plugins/${id}`),
}

/**
 * 用户插件服务端数据（SDK v3 api.data.*）：后端按「用户 + 插件记录 id + key」隔离。
 * 插件沙箱拿不到自己的 id，由宿主桥接层用 runtime.plugin.id 代入这里的 pluginId。
 */
export const pluginDataApi = {
  get: (pluginId: number, key: string) =>
    http.get<{ value: string }>(`/plugins/${pluginId}/data`, { key }),
  set: (pluginId: number, key: string, value: string) =>
    http.put<{ ok: true }>(`/plugins/${pluginId}/data`, { key, value }),
  remove: (pluginId: number, key: string) =>
    http.delete<{ ok: true }>(`/plugins/${pluginId}/data?key=${encodeURIComponent(key)}`),
  keys: (pluginId: number) => http.get<{ keys: string[] }>(`/plugins/${pluginId}/data/keys`),
}

/** 服务端统一 AI 代理（密钥只在后端，用户插件不接触 API Key） */
export interface AIMessage {
  role: 'system' | 'user' | 'assistant'
  content: string
}

export const aiApi = {
  status: () => http.get<{ enabled: boolean; model: string }>('/ai/status'),
  chat: (messages: AIMessage[]) => http.post<{ content: string }>('/ai/chat', { messages }),
}

/** 服务端插件清单里声明的全站页面（pluginId = manifest.name） */
export interface ServerPluginPage {
  pluginId: string
  plugin?: string
  version?: string
  id: string
  title: string
  icon?: string
  scope?: 'user' | 'admin'
  body: UIDescNode[]
}

/** 站长视角：已安装的服务端插件（计数由后端聚合，list 不含 manifest 原文） */
export interface ServerPluginRow {
  id: string | number
  name: string
  version: string
  description?: string
  enabled: boolean
  installedBy?: number
  createdAt?: string
  updatedAt?: string
  pages: number
  routes: number
  events: number
  jobs: number
  runtime?: 'declarative' | 'wasm' | string
  wasmSize?: number
}

/** 全站服务端插件页面（登录用户可读） */
export const serverPluginApi = {
  pages: () => http.get<ServerPluginPage[]>('/server-plugins/pages'),
}

// ===== 站长后台 =====

export interface AdminUserRow extends User {
  createdAt: string
}

export interface AdminUsersPage {
  users: AdminUserRow[]
  total: number
  page: number
  pageSize: number
}

/** 后台用户列表筛选条件（空值表示不限） */
export interface AdminUserFilter {
  kw?: string
  role?: '' | 'user' | 'admin'
  status?: '' | 'active' | 'banned'
}

export const adminApi = {
  /** 概览统计 */
  stats: () => http.get<AdminStats>('/admin/stats'),
  users: (page = 1, pageSize = 20, filter?: AdminUserFilter) =>
    http.get<AdminUsersPage>('/admin/users', { page, pageSize, ...filter }),
  userDetail: (id: number) => http.get<AdminUserDetail>(`/admin/users/${id}`),
  /** 管理员编辑用户资料（昵称 / 邮箱）；角色调整仍走站长专属 setRole */
  updateUser: (id: number, payload: { nickname?: string; email?: string }) =>
    http.put<{ user: AdminUserRow }>(`/admin/users/${id}`, payload),
  ban: (id: number, days: number, reason: string) =>
    http.post<{ ok: true }>(`/admin/users/${id}/ban`, { days, reason }),
  unban: (id: number) => http.post<{ ok: true }>(`/admin/users/${id}/unban`),
  /** 强制下线（不封禁）：断开连接，用户可立即重新登录 */
  kick: (id: number) => http.post<{ ok: true; wasOnline: boolean }>(`/admin/users/${id}/kick`),
  resetPassword: (id: number) =>
    http.post<{ newPassword: string }>(`/admin/users/${id}/reset-password`),
  plugins: (page = 1, pageSize = 20) =>
    http.get<AdminPluginsPage>('/admin/plugins', { page, pageSize }),
  setPluginGlobalDisabled: (name: string, disabled: boolean) =>
    http.post<{ ok: true; affected: number }>('/admin/plugins/global-disable', { name, disabled }),
  /** 按插件名强制卸载（userId=0 表示所有用户） */
  purgePlugin: (name: string, userId = 0) =>
    http.post<{ ok: true; affected: number }>('/admin/plugins/purge', { name, userId }),
  /** 调整角色：设 / 取消站长 */
  setRole: (id: number, role: 'user' | 'admin') =>
    http.post<{ ok: true; changed: boolean }>(`/admin/users/${id}/role`, { role }),
  /** 全站公告：写入系统会话并推送给所有用户 */
  announce: (content: string) =>
    http.post<{ ok: true; convId: number; messageId: number; recipients: number }>(
      '/admin/announce',
      {
        content,
      },
    ),
  audits: (page = 1, pageSize = 20) =>
    http.get<AdminAuditsPage>('/admin/audits', { page, pageSize }),

  /**
   * 群聊管理（只读）：群列表。
   * q 按群名模糊搜索；page 从 1 开始。
   */
  groups: (q = '', page = 1, pageSize = 20) =>
    http.get<AdminGroupListResp>('/admin/groups', { q, page, pageSize }),
  /** 群详情：群信息 + 成员列表（展示时按 owner → admin → member 排序） */
  groupDetail: (id: number) => http.get<AdminGroupDetail>(`/admin/groups/${id}`),
  /** 群消息：before=当前最早消息 id 向上翻页；q 按发送者/内容搜索 */
  groupMessages: (id: number, params: { before?: number; size?: number; q?: string } = {}) =>
    http.get<AdminGroupMessagesResp>(`/admin/groups/${id}/messages`, {
      before: params.before,
      size: params.size ?? 50,
      q: params.q,
    }),

  /** 系统设置：SMTP / Redis / 对象存储（敏感项只回 hasXxx） */
  settings: () => http.get<AdminSettings>('/admin/settings'),
  saveSettings: (payload: AdminSettingsPayload) =>
    http.put<{
      ok: true
      redisNeedsRestart: boolean
      storageNeedsRestart: boolean
      storageApplied: boolean
    }>('/admin/settings', payload),
  testSMTP: (to: string) => http.post<{ ok: true }>('/admin/settings/smtp/test', { to }),
  /** 邮件模板（SMTP 通道的本地 HTML）：查看本地状态 / 下载缺失模板 */
  mailTemplates: () => http.get<{ items: MailTemplateItem[] }>('/admin/mail-templates'),
  syncMailTemplates: (kind?: string) =>
    http.post<{ ok: true; items: MailTemplateSyncItem[] }>(
      '/admin/mail-templates/sync',
      kind ? { kind } : {},
    ),
  /** 对象存储服务商预设 */
  storageProviders: () =>
    http.get<{ providers: S3ProviderView[] }>('/admin/settings/storage/providers'),
  /** 对象存储只读自检（HEAD Bucket），不写对象 */
  testStorage: () =>
    http.post<{ ok: true; provider: string; endpoint: string }>('/admin/settings/storage/test'),

  /** 运维：附件统计 / 孤儿文件清理 / 数据库备份 */
  storageStats: () => http.get<StorageStats>('/admin/storage/stats'),
  gcStorage: (dryRun = false) =>
    http.post<{ ok: true; dryRun: boolean; deleted: number; freedBytes: number }>(
      '/admin/storage/gc',
      { dryRun },
    ),
  backups: () => http.get<{ backups: BackupFile[]; dir: string }>('/admin/backups'),
  runBackup: () => http.post<{ ok: true; file: string }>('/admin/backups'),

  /** 注册邀请码 */
  invites: () => http.get<InviteCode[]>('/admin/invites'),
  createInvites: (body: { maxUses: number; expiresDays: number; count: number }) =>
    http.post<InviteCode[]>('/admin/invites', body),
  disableInvite: (id: number, disabled: boolean) =>
    http.post<{ ok: true }>(`/admin/invites/${id}/disable`, { disabled }),

  /** 在线更新（图形化；仅 install.sh 的 systemd 部署可用） */
  updateStatus: () => http.get<AdminUpdateStatus>('/admin/update/status'),
  updateCheck: (mode?: string) =>
    http.get<AdminUpdateCheck>(mode ? `/admin/update/check?mode=${mode}` : '/admin/update/check'),
  updateStart: (mode?: string) =>
    http.post<{ started: true }>('/admin/update/start', mode ? { mode } : {}),
  /** 更新方式偏好（release=二进制更新 / source=源码更新，仅站长） */
  updateSetMode: (mode: string) => http.post<{ mode: string }>('/admin/update/mode', { mode }),
  /** 自动更新启停（二进制方式；启用需当前登录密码） */
  updateAutoEnable: (password: string) =>
    http.post<{ enabled: boolean }>('/admin/update/auto/enable', { password }),
  updateAutoDisable: () => http.post<{ enabled: boolean }>('/admin/update/auto/disable', {}),
  /** 日志窗口：before<=0 取最新；只回一页（默认 30 行） */
  updateLog: (before = 0, limit = 30) =>
    http.get<AdminUpdateLogWindow>(`/admin/update/log?before=${before}&limit=${limit}`),
  updateJobs: (limit = 20) =>
    http.get<{ jobs: AdminUpdateJob[] }>(`/admin/update/jobs?limit=${limit}`),
  updateJobLog: (id: string, before = 0, limit = 30) =>
    http.get<AdminUpdateLogWindow>(
      `/admin/update/jobs/${encodeURIComponent(id)}/log?before=${before}&limit=${limit}`,
    ),
  /** 实时源码编译更新：启用需当前登录密码（仅站长） */
  updateWatchEnable: (password: string) =>
    http.post<{ enabled: boolean }>('/admin/update/watch/enable', { password }),
  updateWatchDisable: () => http.post<{ enabled: boolean }>('/admin/update/watch/disable', {}),
  /** 开机自启（源码 / 二进制部署可开关；启用 / 关闭需当前登录密码） */
  updateBootSet: (enabled: boolean, password: string) =>
    http.put<{ ok: boolean; boot: AdminBootState }>('/admin/update/boot', { enabled, password }),
  /** 目录配置：源码目录 / 编译物目录 / 前端页面目录（仅站长） */
  updateSetDirs: (body: { sourceDir: string; binaryDir: string; frontendDir: string }) =>
    http.put<AdminUpdateSettings>('/admin/update/dirs', body),
  /** 一键部署：拉全量源码 + 安装工具链 + 全量编译（仅站长，需当前登录密码） */
  updateBootstrap: (password: string) =>
    http.post<{ ok: boolean }>('/admin/update/bootstrap', { password }),
  /** GitHub 登录：返回授权页地址，前端 window.open 跳转 */
  updateGithubLogin: () =>
    http.get<{ url: string; redirect: string }>('/admin/update/github/login'),
  updateGithubLogout: () => http.delete<AdminGitHubState>('/admin/update/github'),
  // 直接在后台配置 GitHub 账号：保存 OAuth App 凭据 / 用个人访问令牌（PAT）直连
  updateGithubSetApp: (body: { clientId: string; clientSecret: string }) =>
    http.put<AdminGitHubState>('/admin/update/github/app', body),
  updateGithubConnectToken: (body: { token: string }) =>
    http.post<AdminGitHubState>('/admin/update/github/token', body),

  /** 服务端插件：list 返回计数视图，install 直接把 manifest JSON 字符串作为 raw body */
  serverPlugins: {
    list: () => http.get<ServerPluginRow[]>('/admin/server-plugins'),
    install: (manifest: string) =>
      rawFetch('/api/admin/server-plugins', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: manifest,
      }).then(async (res) => {
        const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
        if (!res.ok)
          throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '安装失败')
        return data as unknown as ServerPluginRow
      }),
    /** 上传 WASM 二进制（先 install manifest，再用返回 id 上传） */
    uploadWasm: (id: string | number, file: File) =>
      rawFetch(`/api/admin/server-plugins/wasm?id=${encodeURIComponent(String(id))}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/wasm' },
        body: file,
      }).then(async (res) => {
        const data = (await res.json().catch(() => ({}))) as Record<string, unknown>
        if (!res.ok)
          throw new ApiError(
            res.status,
            typeof data.error === 'string' ? data.error : 'WASM 上传失败',
          )
        return data as unknown as ServerPluginRow
      }),
    toggle: (id: string | number, enabled: boolean) =>
      http.patch<ServerPluginRow>(`/admin/server-plugins/${encodeURIComponent(String(id))}`, {
        enabled,
      }),
    remove: (id: string | number) =>
      http.delete<{ ok: true }>(`/admin/server-plugins/${encodeURIComponent(String(id))}`),
  },
}

/** 在线更新：自动更新运行态（并入状态接口） */
export interface AdminAutoUpdateState {
  enabled: boolean
  available: boolean
  intervalMin: number
  lastCheck?: string
  lastTag?: string
  upToDate: boolean
  result?: string // idle / up_to_date / triggered / trigger_failed / check_failed / skipped
  lastError?: string
  nextCheck?: string
  triggeredTag?: string
  skipReason?: string
}

/** 在线更新：状态快照（前端轮询） */
export interface AdminUpdateStatus {
  available: boolean
  busy: boolean
  phase: string // idle / pulling / building / swapping / restarting / restart_skipped / done / failed
  log: AdminUpdateLogWindow
  error?: string
  version: string
  commit: string
  mode?: string // release = 发行版下载 | source = 源码本地编译
  repo?: string // Release 托管仓库（发行版模式展示用）
  progress?: { percent: number; phase: string; bytes: number; total: number }
  auto: AdminAutoUpdateState
  watch?: AdminSourceWatchState
  /** 部署方式：source=源码部署 / binary=二进制部署 / docker=Docker / none=未知 */
  deploy?: string
  /** 目录配置与工具链状态 */
  settings?: AdminUpdateSettings
  /** GitHub 登录态 */
  github?: AdminGitHubState
  /** 开机自启（源码 / 二进制部署可开关） */
  boot?: AdminBootState
}

/** 在线更新：开机自启状态 */
export interface AdminBootState {
  available: boolean
  enabled: boolean
  unit: string
  reason?: string
}

/** 在线更新：目录配置与工具链状态 */
export interface AdminUpdateSettings {
  deploy: string
  unit: string
  sourceDir: string
  binaryDir: string
  frontendDir: string
  gitUrl: string
  sourceReady: boolean
  binaryReady: boolean
  goAvailable: boolean
  nodeReady: boolean
  savedAt?: string
}

/** 在线更新：GitHub 登录态（不含令牌） */
export interface AdminGitHubState {
  clientId: string
  configured: boolean
  loggedIn: boolean
  login: string
  name?: string
  avatarUrl?: string
  htmlUrl?: string
  connectedAt?: string
  scopes?: string
}

/** 更新日志窗口：只带一页（默认 30 行），before 游标向前分页 */
export interface AdminUpdateLogWindow {
  start: number
  end: number
  total: number
  more: boolean
  lines: string[]
}

/** 实时源码编译更新运行态 */
export interface AdminSourceWatchState {
  enabled: boolean
  available: boolean
  /** 本机专属（SOURCE_WATCH_DEFAULT_ON）：false 的机器不显示该区块 */
  hostScoped: boolean
  intervalSec: number
  lastCheck?: string
  nextCheck?: string
  localSha?: string
  remoteSha?: string
  upToDate: boolean
  result?: string
  lastError?: string
  skipReason?: string
  triggeredSha?: string
}

/** 更新任务历史（持久化到 DATA_DIR/logs） */
export interface AdminUpdateJob {
  id: string
  trigger: 'manual' | 'auto'
  mode: string
  startedAt: string
  endedAt?: string
  result: string
  fromSha?: string
  toSha?: string
  linesTotal: number
  logFile: string
}

/** 在线更新：检查结果 */
export interface AdminUpdateCheck {
  upToDate: boolean
  local: string
  remote: string
  remoteTag: string
  remoteMsg: string
  remoteNotes?: string // Release 说明（纯文本展示，服务端已截断）
  assets?: { name: string; size: number; url: string; sha256?: string }[]
}

/** 注册邀请码 */
export interface InviteCode {
  id: number
  code: string
  createdBy: number
  creator: string
  maxUses: number
  uses: number
  expiresAt: string | null
  disabled: boolean
  createdAt: string
}

/** 系统设置（读）：敏感字段只有 hasXxx，永不回显明文 */
export interface S3ProviderView {
  id: string
  label: string
  defaultRegion: string
  endpointTemplate: string
  pathStyle: boolean
}

/** 邮件模板（SMTP 通道的本地 HTML，存 data/email-templates/） */
export interface MailTemplateItem {
  kind: string
  /** 本地文件名 */
  name: string
  /** 模板用途，与云端模板同名 */
  title: string
  exists: boolean
  bytes: number
  url: string
}

/** 同步结果：local = 本地已有；downloaded = 本次下载；builtin = 下载失败退回内置；failed = 出错 */
export interface MailTemplateSyncItem {
  kind: string
  status: 'local' | 'downloaded' | 'builtin' | 'failed'
  bytes?: number
  error?: string
}

export interface AdminSettings {
  smtp: {
    provider: string
    apiUrl: string
    hasApiKey: boolean
    /** 腾讯云 SES（provider=ses）；SecretKey 永不回显 */
    sesSecretId: string
    hasSesSecretKey: boolean
    sesRegion: string
    /** 验证码模板（变量 code / minutes） */
    sesTemplateId: string
    /** 重置密码模板（变量 token / minutes） */
    sesResetTemplateId: string
    /** 登录通知模板（变量 loginTime / username） */
    sesLoginTemplateId: string
    /** 通知模板（变量 noticeTitle / noticeContent） */
    sesNoticeTemplateId: string
    /** 公告模板（变量） */
    sesAnnounceTemplateId: string
    host: string
    port: string
    user: string
    from: string
    hasPass: boolean
    /** 发信风控（0 = 关闭该策略） */
    noticeDedupMinutes: number
    dailyLimit: number
    intervalSeconds: number
  }
  redis: { addr: string; db: string; hasPass: boolean }
  storage: {
    provider: string
    endpoint: string
    region: string
    bucket: string
    accessKey: string
    /** AccessKey 已保存（完整回显，仅作状态标记） */
    hasAccessKey: boolean
    hasSecretKey: boolean
    /** 对外访问前缀（CDN），留空按 endpoint/bucket 拼 */
    publicBase: string
  }
  /** 站点信息（改了即时生效） */
  site: SiteConfig
  /** 聊天规则（即时生效） */
  chat: ChatRules
  /** 上传体积上限（MB，即时生效） */
  upload: UploadLimits
  /** 登录安全策略 */
  security: SecurityRules
  smtpEnabled: boolean
  redisEnabled: boolean
  /** 对象存储是否已生效（endpoint/bucket/AK/SK 四项齐全才为 true） */
  storageApplied: boolean
  /** Redis 限流器在启动时构造，改动需重启 */
  redisNeedsRestart: boolean
  /** 直传失败是否允许服务器中转（顶层字段） */
  uploadRelayFallback?: boolean
}

/** 站点公开配置（GET /api/site，无需登录） */
export interface SiteConfig {
  name: string
  allowRegister: boolean
  /** 维护模式：非管理员只见维护页 */
  maintenanceMode: boolean
  maintenanceMessage: string
  /** 注册是否需要邀请码 */
  requireInviteCode: boolean
  /** 注册是否必填邮箱（开关开启即必填，首个账号也必填） */
  requireEmail: boolean
  /** 注册是否还需要邮箱验证码（开关 && SMTP 可用 && 已有账号；首个账号豁免） */
  requireEmailVerify: boolean
  maxMessageLength: number
  recallMinutes: number
  maxGroupMembers: number
  maxImageMB: number
  maxAudioMB: number
  maxFileMB: number
  /** 视频单条上限（MB） */
  maxVideoMB: number
  /** 语音/视频通话总开关（站长后台可关） */
  call: { enabled: boolean }
  /** 直传失败是否允许回退服务器中转（默认 false；老后端不传时按关闭处理） */
  uploadRelayFallback?: boolean
  /** 端到端加密全局开关（老后端不传时按开启处理） */
  e2eeEnabled?: boolean
}

export interface ChatRules {
  maxMessageLength: number
  recallMinutes: number
  maxGroupMembers: number
  /** 敏感词（换行分隔），命中的文本消息会被服务端拒绝 */
  blockedWords: string
}

export interface UploadLimits {
  maxImageMB: number
  maxAudioMB: number
  maxFileMB: number
  maxVideoMB: number
  /** 本地上传目录总配额（MB，0=不限制） */
  maxStorageMB: number
}

/** 运维：本地附件用量 */
export interface StorageStats {
  files: number
  bytes: number
  referenced: number
  orphans: number
  orphanBytes: number
}

/** 运维：数据库备份文件 */
export interface BackupFile {
  name: string
  size: number
  createdAt: string
}

/** 系统设置（写）：敏感字段留空表示不修改 */
export interface AdminSettingsPayload {
  smtp: {
    provider: string
    apiUrl: string
    apiKey?: string
    /** 腾讯云 SES：SecretKey 留空表示不修改 */
    sesSecretId: string
    sesSecretKey?: string
    sesRegion: string
    sesTemplateId: string
    sesResetTemplateId: string
    sesLoginTemplateId: string
    sesNoticeTemplateId: string
    sesAnnounceTemplateId: string
    host: string
    port: string
    user: string
    from: string
    pass?: string
    noticeDedupMinutes: number
    dailyLimit: number
    intervalSeconds: number
  }
  redis: { addr: string; db: string; pass?: string }
  storage: {
    provider: string
    endpoint: string
    region: string
    bucket: string
    accessKey: string
    hasAccessKey?: boolean
    secretKey?: string
    publicBase?: string
  }
  site: {
    name: string
    allowRegister: boolean
    maintenanceMode: boolean
    maintenanceMessage: string
    requireInviteCode: boolean
    requireEmailVerify: boolean
    /** 语音/视频通话开关（optional：老后端不传时保持默认） */
    callEnabled?: boolean
    /** 端到端加密全局开关（仅管理端可改，默认开启） */
    e2eeEnabled?: boolean
  }
  chat: ChatRules
  upload: UploadLimits
  security: SecurityRules
  /** 直传失败是否允许服务器中转（顶层字段） */
  uploadRelayFallback?: boolean
}

export interface SecurityRules {
  loginMaxAttempts: number
  loginLockMinutes: number
}

/** 站点公开信息（登录页也用，不需要 token） */
export const siteApi = {
  get: () => http.get<SiteConfig>('/site'),
  /**
   * 带 If-None-Match 的轮询：服务端命中 ETag 时返回 304（无响应体）。
   * 每 30 秒一次的站点配置检查因此不必反复传输同一份 JSON；
   * 304 保留内存中的配置对象引用，也不会触发订阅方重算。
   */
  getWithEtag: async (
    etag: string,
  ): Promise<
    { notModified: true; etag: string } | { notModified: false; config: SiteConfig; etag: string }
  > => {
    const res = await rawFetch('/api/site', {
      headers: etag ? { 'If-None-Match': etag } : {},
    })
    if (res.status === 304) return { notModified: true, etag }
    if (!res.ok) throw new ApiError(res.status, `请求失败（${res.status}）`)
    const raw = await res.text()
    let data: unknown
    try {
      data = raw ? JSON.parse(raw) : null
    } catch {
      throw new ApiError(502, '服务返回了无法解析的响应')
    }
    if (!data || typeof data !== 'object') {
      throw new ApiError(502, '服务返回了非对象响应')
    }
    return { notModified: false, config: data as SiteConfig, etag: res.headers.get('ETag') ?? '' }
  },
}

/** 站长操作审计记录 */
export interface AdminAudit {
  id: number
  adminId: number
  action: string
  targetType: string
  targetId: number
  targetName: string
  detail: string
  ip: string
  createdAt: string
}

export interface AdminAuditsPage {
  audits: AdminAudit[]
  total: number
  page: number
  pageSize: number
}

/** 站长概览：用户 / 会话 / 消息 / 插件 / 在线 / 运行时长 */
export interface AdminStats {
  users: { total: number; today: number; banned: number; admins: number }
  conversations: { single: number; group: number }
  messages: { total: number; today: number }
  plugins: { installed: number; enabled: number; disabled: number }
  online: number
  uptimeSeconds: number
  goVersion: string
}

/** 站长视角：单个用户详情 */
export interface AdminUserDetail {
  user: AdminUserRow
  stats: { conversations: number; messages: number; plugins: number }
  online: boolean
}

// ===== 系统信息 =====

export interface VersionInfo {
  version: string
  commit: string
  buildTime: string
}

export const systemApi = {
  /** 当前构建版本（免鉴权，用于核对升级是否生效） */
  version: () => http.get<VersionInfo>('/version'),
}

/** 站长视角：按插件名聚合的行 */
export interface AdminPluginRow {
  name: string
  version: string
  installCount: number
  enabledCount: number
  globalDisabled: boolean
  createdAt: string
}

export interface AdminPluginsPage {
  plugins: AdminPluginRow[]
  total: number
  page: number
  pageSize: number
}

/** 站长转让记录（站长发起，目标账号确认后生效） */
export interface OwnerTransfer {
  id: number
  status: 'pending' | 'accepted' | 'declined' | 'cancelled' | 'expired'
  fromUserId: number
  fromUsername: string
  fromNickname: string
  toUserId: number
  toUsername: string
  toNickname: string
  createdAt: string
  expiresAt?: string
}

/** 与我相关的转让状态：incoming 等我确认、outgoing 等我撤回或对方确认 */
export interface OwnerPending {
  incoming: OwnerTransfer[]
  outgoing: OwnerTransfer | null
  isOwner: boolean
}

/** 可以接手站长的账号（站长与管理员） */
export interface OwnerStaff {
  id: number
  username: string
  nickname: string
  role: 'user' | 'admin'
  owner: boolean
}

/** 站长转让接口：发起、确认、撤回都要求登录态 */
export const ownerApi = {
  pending: () => http.get<OwnerPending>('/admin/ownership/pending'),
  staff: () => http.get<{ staff: OwnerStaff[] }>('/admin/ownership/staff'),
  transfer: (toUserId: number) =>
    http.post<{ ok: boolean; transfer: OwnerTransfer }>('/admin/ownership/transfer', { toUserId }),
  respond: (id: number, accept: boolean) =>
    http.post<{ ok: boolean; accepted: boolean }>('/admin/ownership/respond', { id, accept }),
  cancel: (id: number) => http.post<{ ok: boolean }>('/admin/ownership/cancel', { id }),
}

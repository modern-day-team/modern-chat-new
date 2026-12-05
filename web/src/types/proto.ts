/**
 * ModernChat 前后端契约类型（WS 协议见设计文档 §7，REST 见 §6）。
 * 约定：服务端 JSON 字段一律 camelCase。
 */

// ===== 用户 =====

export interface User {
  id: number
  username: string
  nickname: string
  avatarColor: string
  /** 自定义头像 data URL（256×256）；空表示用默认头像。详情 / 资料卡用这张 */
  avatar?: string
  /** 64×64 头像缩略图；列表类视图优先用它，老数据为空时回退到 avatar */
  avatarThumb?: string
  email?: string | null
  role: 'user' | 'admin'
  /** 站长标记：只有站长本人为 true（DB 里 role=owner 归一为 admin） */
  owner?: boolean
  bannedUntil?: string | null
  banReason?: string | null
  /** 仅本人详情（GET /api/me）返回，UserBrief 不含 */
  createdAt?: string
}

export interface AuthPayload {
  token: string
  user: User
}

/** 登录结果：未开两步验证 = AuthPayload；已开启 = 先拿票据，verify 通过才发 JWT */
export type LoginResult =
  | AuthPayload
  | { twofa: true; ticket: string; method: '' | 'app' | 'email' }

/** 两步验证状态（仅本人可见，设置页展示） */
export interface TwofaStatus {
  enabled: boolean
  method: '' | 'app' | 'email'
  email: boolean
}

/** 启用两步验证的一次性恢复码（明文仅此一次下发） */
export interface TwofaEnableResult {
  ok: true
  recoveryCodes: string[]
}

/** 登录会话（设置页展示各端设备，支持单设备下线） */
export interface UserSession {
  id: number
  platform: 'web' | 'desktop' | 'mobile' | 'tablet' | 'other'
  clientType: string
  appVersion: string
  ip: string
  createdAt: string
  lastSeenAt: string
  /** 是否为签发本次请求的设备 */
  current: boolean
}

/** /api/client/version 版本探测结果（免鉴权） */
export interface ClientVersionInfo {
  version: string
  minVersion: string
  upgradeRequired: boolean
  message?: string
}

// ===== 会话 =====

/** 1=单聊 2=群聊 3=系统公告会话 */
export type ConvType = 1 | 2 | 3

export interface Conversation {
  id: number
  type: ConvType
  /** 群名；单聊为 null，展示时取 peer 昵称 */
  name: string | null
  /** 群头像地址；单聊为空（用 peer 的资料） */
  avatar?: string
  /** 单聊对方的公开信息（服务端拼装）；群聊为 null */
  peer: Pick<User, 'id' | 'username' | 'nickname' | 'avatarColor' | 'avatarThumb' | 'avatar'> | null
  ownerId: number | null
  memberCount: number
  lastMessageId: number | null
  lastMessageAt: string | null
  lastMessagePreview: string | null
  /** 最后一条消息的类型：image/audio/sticker/video 时列表里显示占位文案而不是文件地址 */
  lastMessageType: string | null
  /** 当前用户已读游标（离线补齐与多端同步用） */
  lastReadMessageId?: number
  unreadCount: number
  /** 置顶（个人设置，不影响其他成员） */
  pinned: boolean
  /** 免打扰：红点显示为小圆点，不显示数字 */
  muted: boolean
  /** 归档：从默认会话列表收起，可在「归档」筛选里查看 */
  archived?: boolean
  /** 群全员禁言（群主/管理员不受影响） */
  muteAll?: boolean
  /** 有未读的 @我 消息：免打扰时也要提示「有人@我」 */
  mentionUnread: boolean
  /** 群公告（仅群聊），空串表示没有 */
  announcement: string
  announcementAt: string | null
  /** 公告发布者昵称 */
  announcementBy: string
}

export interface ConversationMember {
  userId: number
  role: 'owner' | 'admin' | 'member'
  joinedAt: string
  /** 禁言截止时间；null/过期表示未禁言 */
  mutedUntil?: string | null
  user: Pick<User, 'id' | 'username' | 'nickname' | 'avatarColor' | 'avatarThumb' | 'avatar'>
}

// ===== 消息 =====

/** 引用消息的摘要（服务端截断到 60 字，只用于渲染引用块） */
export interface ReplyBrief {
  id: number
  senderId: number
  senderNickname: string
  msgType: string
  content: string
  isRecalled: boolean
}

/** 单条消息上某个表情的聚合 */
export interface ReactionView {
  emoji: string
  count: number
  mine: boolean
}

export interface Message {
  id: number
  conversationId: number
  senderId: number
  clientMsgId: string
  /** 本期固定 'text'，插件可注册自定义类型 */
  msgType: string
  content: string
  isRecalled: boolean
  /** 服务端撤回时间（RFC3339）；撤回提示显示满 3 分钟后前端不再渲染该条消息 */
  recalledAt?: string | null
  /** 编辑时间；有值表示消息被编辑过 */
  editedAt?: string | null
  /** 单聊送达时间（客户端确认收到后由服务端回传；仅本地状态） */
  deliveredAt?: string | null
  /** 表情回应聚合（随历史分页下发） */
  reactions?: ReactionView[]
  /** 引用的消息 id（须同会话） */
  replyToId?: number | null
  /** 引用消息的摘要（服务端装配，前端直接渲染） */
  replyTo?: ReplyBrief | null
  /** 被 @ 的用户 id（仅群聊） */
  mentions?: number[]
  /** 是否是转发来的消息（气泡上标注「转发」） */
  forwarded?: boolean
  /** 站点管理员删除时间：非 null 表示对全体成员不可见（前端一般不直接渲染） */
  adminDeletedAt?: string | null
  /** 执行管理员删除的用户 id */
  adminDeletedBy?: number | null
  createdAt: string
  /** 前端本地状态：已发出未确认 */
  pending?: boolean
  /** 前端本地状态：发送失败 */
  failed?: boolean
}

// ===== 收藏 =====

/** 收藏夹条目（GET /api/favorites），带消息与会话的展示信息 */
export interface FavoriteItem {
  messageId: number
  conversationId: number
  convType: ConvType
  /** 会话名：群聊为群名，单聊为对方昵称 */
  convName: string
  senderId: number
  senderNickname: string
  msgType: string
  content: string
  isRecalled: boolean
  createdAt: string
  favoritedAt: string
}

// ===== 消息搜索 =====

/** 消息搜索结果（GET /api/search/messages） */
export interface SearchHit {
  messageId: number
  conversationId: number
  convType: ConvType
  convName: string
  senderId: number
  senderNickname: string
  msgType: string
  content: string
  createdAt: string
}

// ===== 好友 =====

/** 0=待申请 1=已通过 2=已拒绝 */
export type FriendStatus = 0 | 1 | 2

export interface FriendItem {
  /** 关系记录 id（user_id 维度，即 /api/friends 列表项 id） */
  id: number
  friend: Pick<User, 'id' | 'username' | 'nickname' | 'avatarColor' | 'avatarThumb' | 'avatar'>
  status: FriendStatus
  createdAt: string
}

export interface FriendRequestItem {
  id: number
  from: Pick<User, 'id' | 'username' | 'nickname' | 'avatarColor' | 'avatarThumb' | 'avatar'>
  createdAt: string
}

// ===== 插件 =====

export interface Plugin {
  id: number
  name: string
  version: string
  description: string
  permissions: string[]
  allowedHosts: string[]
  /** 宿主能力要求（当前只有 sdk），安装时服务端已校验兼容性 */
  engines: Record<string, string>
  /** 依赖的同名插件及版本范围，启用时服务端检查、抽屉提前提示 */
  dependencies: string[]
  enabled: boolean
  globalDisabled: boolean
  installedBy: number
  createdAt: string
}

// ===== WebSocket 帧（§7） =====

export type ClientFrame =
  | {
      type: 'chat'
      convId: number
      clientMsgId: string
      content: string
      msgType?: string
      /** 引用的消息 id（须同会话） */
      replyToId?: number
      /** 被 @ 的用户 id（仅群聊） */
      mentions?: number[]
      forwarded?: boolean
    }
  | { type: 'typing'; convId: number }
  | { type: 'read'; convId: number; upToId: number }
  | { type: 'recall'; messageId: number }
  | { type: 'edit'; messageId: number; content: string }
  | { type: 'reaction'; messageId: number; emoji: string; action: 'set' | 'remove' }
  | { type: 'delivered'; messageId: number }
  | { type: 'call.invite'; callId: string; toUserId: number; convId?: number; mediaType: 'audio' | 'video' }
  | { type: 'call.accept' | 'call.reject'; callId: string }
  // offer/answer/ice 的目标设备由服务端按 callId 推导，客户端不传 toSid
  | { type: 'call.offer' | 'call.answer'; callId: string; sdp: string }
  | { type: 'call.ice'; callId: string; candidate: string }
  | { type: 'call.hangup'; callId: string }
  | { type: 'ping' }

export type ServerFrame =
  | {
      type: 'message'
      id: number
      convId: number
      /** 发送者。普通消息帧只带 id；系统公告帧额外带 nickname，故 nickname 可选 */
      from: { id: number; nickname?: string }
      content: string
      /** 'text' 或插件注册的自定义类型 */
      msgType: string
      /** 服务端插件（handler: true）通过 message.send 附带的自定义载荷，普通消息没有 */
      pluginPayload?: unknown
      clientMsgId?: string
      /** 引用摘要（服务端随帧下发，无需回查） */
      replyToId?: number
      replyTo?: ReplyBrief
      /** 被 @ 的用户 id */
      mentions?: number[]
      forwarded?: boolean
      createdAt: string
    }
  | { type: 'recall'; messageId: number; convId: number; recalledAt?: string }
  | { type: 'message_update'; id: number; convId: number; content: string; editedAt: string }
  | {
      type: 'reaction'
      messageId: number
      convId: number
      emoji: string
      /** set 时该用户此前回应的表情（可能为空） */
      before?: string
      userId: number
      action: 'set' | 'remove'
    }
  | { type: 'message_delivered'; messageId: number; convId: number; userId: number }
  /** 管理员删除违规消息：所有端都要从聊天记录移除 */
  | { type: 'message_admin_deleted'; messageId: number; convId: number }
  | { type: 'read'; convId: number; userId: number; upToId: number }
  | { type: 'typing'; convId: number; userId: number }
  | { type: 'presence'; userId: number; online: boolean }
  /** 昵称 / 头像变更：好友、同会话成员与本人其他端据此就地更新，无需刷新 */
  | {
      type: 'user_change'
      userId: number
      nickname: string
      avatar: string
      avatarColor: string
    }
  /** meta=true 表示成员/群名/公告等元信息变更（需重拉成员与群文件）；纯新消息不带 */
  | { type: 'conv_change'; convId: number; meta?: boolean }
  | { type: 'kicked'; reason: string }
  | { type: 'call.incoming'; callId: string; fromUserId: number; fromSid: string; nickname?: string; avatar?: string; mediaType: 'audio' | 'video' }
  | { type: 'call.accepted'; callId: string; fromSid: string }
  | { type: 'call.rejected' | 'call.busy' | 'call.ended'; callId: string; reason?: string }
  | { type: 'call.offer' | 'call.answer'; callId: string; sdp: string }
  | { type: 'call.ice'; callId: string; candidate: string }
  | { type: 'pong' }
  /** 带 clientMsgId 表示某条上行消息被拒（禁言/敏感词/拉黑等），前端据此立即定位失败的乐观消息 */
  | { type: 'error'; reason: string; clientMsgId?: string }

// ===== 描述式 UI（§8.2，白名单组件） =====

export type DeclarativeComponent =
  | 'text'
  | 'image'
  | 'button'
  | 'input'
  | 'select'
  | 'card'
  | 'list'
  | 'divider'
  | 'link'
  // 数据展示类
  | 'table'
  | 'progress'
  | 'badge'
  // 交互控件：textarea / checkbox / switch / segmented
  | 'textarea'
  | 'checkbox'
  | 'switch'
  | 'segmented'
  // SDK v5 UI 面：结构 / 状态 / 宿主文件选择
  | 'tabs'
  | 'steps'
  | 'empty'
  | 'loading'
  | 'upload'

export interface UIDescNode {
  component: DeclarativeComponent
  props: Record<string, unknown>
  /** button/input 触发时回传给插件的动作名 */
  action?: string
  /** card/list 的子节点 */
  children?: UIDescNode[]
}

export interface PanelDesc {
  kind: 'panel'
  title: string
  body: UIDescNode[]
}

/** 用户插件注册的全站页面（SDK v3；id 在同一插件内唯一，整站路由 /plugin/:pluginId/:pageId） */
export interface PageDesc {
  id: string
  title: string
  icon?: string
  /** 可见范围：user=所有登录用户（默认），admin=仅站长 */
  scope?: 'user' | 'admin'
  body: UIDescNode[]
}

// ===== 管理后台：群聊管理（旧站迁移 §8，只读） =====

/** 群列表行 */
export interface AdminGroupRow {
  id: number
  name: string
  ownerId: number
  ownerName: string
  memberCount: number
  messageCount: number
  createdAt: string
}

export interface AdminGroupListResp {
  total: number
  items: AdminGroupRow[]
}

/** 群成员（后台只读视图；按 owner → admin → member 排序展示） */
export interface AdminGroupMember {
  userId: number
  username: string
  nickname: string
  role: 'owner' | 'admin' | 'member'
  joinedAt: string
}

/** 群详情：群列表行 + 公告 + 成员 */
export interface AdminGroupDetail extends AdminGroupRow {
  announcement: string
  members: AdminGroupMember[]
}

/** 群消息（后台只读视图，含撤回 / 管理员删除标记） */
export interface AdminGroupMessage {
  id: number
  senderId: number
  senderName: string
  content: string
  /** text / image / file 等，与前端消息类型一致 */
  msgType: string
  createdAt: string
  /** 用户撤回的消息 */
  isRecalled: boolean
  /** 被管理员删除的消息 */
  adminDeleted: boolean
}

export interface AdminGroupMessagesResp {
  items: AdminGroupMessage[]
  /** 是否还有更早的消息（before=当前最早消息 id 继续向上翻） */
  hasMore: boolean
}

/** 在线更新：状态快照（前端轮询） */
export interface AdminUpdateStatus {
  available: boolean
  busy: boolean
  phase: string
  log: AdminUpdateLogWindow
  error?: string
  version: string
  commit: string
  mode?: string
  repo?: string
  progress?: { percent: number; phase: string; bytes: number; total: number }
  auto: AdminAutoUpdateState
  watch?: AdminSourceWatchState
}

export interface AdminUpdateLogWindow {
  start: number
  end: number
  total: number
  more: boolean
  lines: string[]
}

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

export interface AdminAutoUpdateState {
  enabled: boolean
  available: boolean
  intervalMin: number
  lastCheck?: string
  lastTag?: string
  upToDate: boolean
  result?: string
  lastError?: string
  nextCheck?: string
  triggeredTag?: string
  skipReason?: string
}

/** 在线更新：检查结果 */
export interface AdminUpdateCheck {
  upToDate: boolean
  local: string
  remote: string
  remoteTag: string
  remoteMsg: string
  remoteNotes?: string
  assets?: { name: string; size: number; url: string; sha256?: string }[]
}

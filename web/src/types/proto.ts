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
  /** 我在该群里的成员角色（owner / admin / member，单聊为空） */
  myRole?: 'owner' | 'admin' | 'member' | ''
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
  /** user（缺省）或 agent；agent 消息 senderId=0，发送者信息走下方快照字段 */
  senderKind?: 'user' | 'agent'
  senderAgentId?: number
  /** Agent 名称/头像色快照：Agent 改名或解绑后历史消息仍可正确显示 */
  senderAgentName?: string
  senderAgentAvatarColor?: string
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
  /** 前端本地状态：流式 Agent 消息对应的 run id（历史消息没有） */
  agentRunId?: number
  createdAt: string
  /** 前端本地状态：已发出未确认 */
  pending?: boolean
  /** 前端本地状态：发送失败 */
  failed?: boolean
  /** 前端本地状态：E2EE 密文正在解密（content 是占位文案，cipherContent 保留原密文） */
  decrypting?: boolean
  /** 前端本地状态：解密期间保留的原密文，写本地缓存时回填 */
  cipherContent?: string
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

/** 我发出的、待处理的好友申请 */
export interface FriendOutgoingItem {
  id: number
  to: Pick<User, 'id' | 'username' | 'nickname' | 'avatarColor' | 'avatarThumb' | 'avatar'>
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

// ===== Agent 运行时（P0，§3.2.2 / §3.3.2） =====

/** 我创建的 Agent（GET /api/agents）：含提示词与配额，仅 owner 可见 */
export interface Agent {
  id: number
  ownerId: number
  name: string
  avatarColor: string
  /** 空串表示使用服务端默认 AI_MODEL */
  model: string
  systemPrompt: string
  enabled: boolean
  /** 每个调用者每分钟最多触发次数 */
  ratePerMin: number
  /** 每个调用者每日最多 run 数 */
  dailyLimit: number
  /** 单次回复的 max_tokens */
  maxTokens: number
  createdAt: string
}

/** 会话内可见的 Agent 摘要：不含提示词、模型与配额 */
export interface AgentBrief {
  id: number
  ownerId: number
  name: string
  avatarColor: string
  enabled: boolean
}

export type AgentRunStatus = 'running' | 'done' | 'failed' | 'canceled' | 'timeout'

export interface AgentRun {
  id: number
  convId: number
  agentId: number
  /** 触发者 */
  userId: number
  triggerMessageId: number
  status: AgentRunStatus
  /** 已写入的最大增量序号；0 表示还没有增量 */
  lastSeq: number
  error?: string
  /** 成功结束时落库的回复消息 id；失败且有部分回复时也可能存在 */
  messageId?: number
  startedAt: string
  endedAt?: string
}

/** 流式增量（P0 只有 delta；tool_call / approval 预留给 P1/P2） */
export interface AgentRunEvent {
  seq: number
  kind: 'delta' | 'tool_call' | 'approval' | 'error'
  text?: string
  payload?: unknown
  createdAt: string
}

export type AgentApprovalStatus = 'pending' | 'approved' | 'rejected' | 'timeout' | 'canceled'

/** 前端审批卡片状态（不落消息表；由 agent_tool_call / agent_approval 驱动） */
export interface AgentApprovalState {
  approvalId: number
  runId: number
  convId: number
  tool: string
  risk: string
  argsSummary: string
  status: AgentApprovalStatus
  expiresAt?: string
}

export interface AgentWorkflow {
  id: number
  ownerId: number
  agentId: number
  convId: number
  name: string
  prompt: string
  intervalMinutes: number
  enabled: boolean
  nextRunAt: string
  lastRunAt?: string
  lastError?: string
  createdAt: string
}

export interface AgentAudit {
  id: number
  runId: number
  agentId: number
  conversationId: number
  actorId: number
  action: string
  risk: string
  status: string
  /** P1 审计链：上一条审计的 hash（空串=链首/P0 存量行） */
  prevHash: string
  hash: string
  inputHash: string
  outputHash: string
  detail: string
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
  /** 通话进行中上报已用秒数（用于挂断结算去重）；配额由 HTTP /api/call/usage 累加 */
  | { type: 'call.usage'; callId: string; seconds: number }
  /** 通话中切换媒体类型（语音 <-> 视频）：任一方发起，服务端广播 call.switched */
  | { type: 'call.switch'; callId: string; mediaType: 'audio' | 'video' }
  /** 上报自己摄像头/屏幕共享是否开启（供对端自动切换判断） */
  | { type: 'call.video-state'; callId: string; video: boolean }
  /** 上报当前媒体连接的传输信息（协议/端口/候选类型/中转类型），后台「通话管理」展示用 */
  | {
      type: 'call.transport'
      callId: string
      protocol: 'udp' | 'tcp' | ''
      port: number
      candidateType: 'host' | 'srflx' | 'prflx' | 'relay' | ''
      relayKind: 'turn' | 'sfu' | 'none' | ''
    }
  /**
   * 服务器中转（SFU）连接失败时的重试进度 / 诊断信息：服务端原样转发给对端设备。
   * retry = 第 attempt 次失败正在重连；final = 10 次都失败，附带本端诊断（是否拿到
   * TURN 中继候选、探测耗时与健康分），双方据此判定问题出在哪一方并给出对应提示。
   */
  | {
      type: 'call.diag'
      callId: string
      phase: 'retry' | 'final'
      attempt: number
      reason: string
      hasRelay?: boolean
      relayMs?: number
      score?: number
    }
  /** 群聊语音通话（mesh）：加入/离开/离开后的成员快照由服务端广播 call.group.state */
  | { type: 'call.group.join'; callId: string; convId: number; mediaType: 'audio' }
  | { type: 'call.group.leave'; callId: string }
  | { type: 'call.group.offer' | 'call.group.answer'; callId: string; toUserId: number; sdp: string }
  | { type: 'call.group.cand'; callId: string; toUserId: number; candidate: string }
  | { type: 'call.group.relay'; callId: string }
  /** 群聊语音通话邀请：邀请群内成员加入当前群通话 */
  | { type: 'call.group.invite'; callId: string; toUserId: number }
  /** 触发 Agent：content 会先作为调用者的普通消息落库并广播，再启动流式 run */
  | { type: 'agent.invoke'; convId: number; agentId: number; clientMsgId: string; content: string }
  /** 取消运行中的 Agent；仅触发者或群主/管理员 */
  | { type: 'agent.cancel'; convId: number; runId: number }
  /** 审批写/外部副作用工具；仅触发者或群主/管理员 */
  | { type: 'agent.approve'; convId: number; approvalId: number; decision: 'approve' | 'reject' }
  | { type: 'ping' }

export type ServerFrame =
  | {
      type: 'message'
      id: number
      convId: number
      /** 发送者。普通消息帧只带 id；系统公告/Agent 帧可带 nickname，故 nickname 可选 */
      from: { id: number; nickname?: string; kind?: 'user' | 'agent'; agentId?: number; avatarColor?: string }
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
  /** 会话 E2EE 开关变化：关闭只允许群主/管理员，其他端据此同步加密态 */
  | { type: 'e2ee_state'; convId: number; enabled: boolean; byUserId: number }
  /** Agent 流式开始；seq 固定 0，后续 delta 从 1 递增 */
  | { type: 'agent_start'; convId: number; runId: number; agentId: number; clientMsgId: string; seq: 0; startedAt: string }
  /** Agent 增量；客户端按 (runId, seq) 去重并拼接 */
  | { type: 'agent_delta'; convId: number; runId: number; seq: number; text: string }
  /** 成功结束；最终回复同时以普通 message 帧广播 */
  | { type: 'agent_end'; convId: number; runId: number; messageId: number; seq: number; endedAt: string }
  /** Agent 工具调用追踪；approvalId 仅写/外部副作用工具出现 */
  | {
      type: 'agent_tool_call'
      convId: number
      runId: number
      approvalId?: number
      tool: string
      risk: string
      argsSummary: string
      seq: number
    }
  /** 审批状态：pending 需人类决策，approved/rejected/timeout/canceled 为终态 */
  | {
      type: 'agent_approval'
      convId: number
      runId: number
      approvalId: number
      status: AgentApprovalStatus
      expiresAt?: string
      seq: number
    }
  /** invoke 级失败（无 runId）或 run 级失败/取消/超时；messageId 表示已保存部分回复 */
  | {
      type: 'agent_error'
      convId: number
      runId?: number
      agentId?: number
      clientMsgId?: string
      seq?: number
      messageId?: number
      reason: string
    }
  | { type: 'kicked'; reason: string }
  | { type: 'call.incoming'; callId: string; fromUserId: number; fromSid: string; nickname?: string; avatar?: string; mediaType: 'audio' | 'video' }
  | { type: 'call.accepted'; callId: string; fromSid: string }
  /** 视频通话走 SFU 时，服务端下发的短期房间令牌（按 callId 隔离媒体） */
  | { type: 'call.sfu'; callId: string; token: string }
  /** 通话已切换媒体类型（语音 <-> 视频）：by 为发起切换的用户 id */
  | { type: 'call.switched'; callId: string; mediaType: 'audio' | 'video'; by: number }
  /** 对端上报的摄像头/屏幕共享状态（用于自动切换媒体类型） */
  | { type: 'call.peer-state'; callId: string; video: boolean }
  /** 对端的服务器中转连接失败重试 / 诊断信息（fromUserId 为发送方） */
  | {
      type: 'call.diag'
      callId: string
      fromUserId: number
      phase: 'retry' | 'final'
      attempt: number
      reason: string
      hasRelay?: boolean
      relayMs?: number
      score?: number
    }
  | { type: 'call.rejected' | 'call.busy' | 'call.ended'; callId: string; reason?: string }
  | { type: 'call.offer' | 'call.answer'; callId: string; sdp: string }
  | { type: 'call.ice'; callId: string; candidate: string }
  /** 群聊语音通话：成员快照（加入/离开后服务端广播），以及成员间定向信令 */
  | {
      type: 'call.group.state'
      callId: string
      convId: number
      mediaType: 'audio' | 'video'
      members: Array<{ userId: number; nickname: string; avatar?: string }>
    }
  | { type: 'call.group.peer'; callId: string; convId: number; fromUserId: number; peerType: 'offer' | 'answer' | 'cand'; sdp?: string; candidate?: string }
  | { type: 'call.group.relay'; callId: string }
  | { type: 'call.group.ended'; callId: string; reason?: string }
  /** 群聊语音通话邀请：被邀请人收到后弹提示「来自：{群聊}的{邀请人}邀请你进行群聊语音通话」 */
  | {
      type: 'call.group.invite'
      callId: string
      convId: number
      convName: string
      inviterId: number
      inviterName: string
      mediaType: 'audio' | 'video'
    }
  | { type: 'pong' }
  /** 带 clientMsgId 表示某条上行消息被拒（禁言/敏感词/拉黑等），前端据此立即定位失败的乐观消息 */
  | { type: 'error'; reason: string; clientMsgId?: string }
  /** 服务更新即将重启：所有在线连接会被断开，前端需提示用户 */
  | { type: 'server_restart'; message: string }
  /** 管理员断开全部连接：客户端提示后自动重连，不退出登录 */
  | { type: 'disconnected'; message?: string }
  /** 管理员批量断开通话后的提示（call.ended reason=admin 配套） */
  | { type: 'notice'; level?: 'info' | 'warning'; message: string }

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
  // 富文本：宿主用安全解析器渲染 markdown 原文（禁 v-html，链接仅 http(s)）
  | 'markdown'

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



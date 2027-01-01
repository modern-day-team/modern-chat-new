import type { Message, UIDescNode, User } from '@/types/proto'

export interface MessagesPage {
  messages: Message[]
  /** 是否还有更早消息 */
  hasMore: boolean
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

/** 群邀请链接（免登录可查群信息，加入需要登录） */
export interface InviteInfo {
  convId: number
  name: string | null
  avatar: string
  memberCount: number
}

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

export interface AgentWorkflowInput {
  name: string
  agentId: number
  convId: number
  prompt: string
  intervalMinutes: number
  enabled?: boolean
}

/** 服务端统一 AI 代理（密钥只在后端，用户插件不接触 API Key） */
export interface AIMessage {
  role: 'system' | 'user' | 'assistant'
  content: string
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

export interface AdminUserRow extends User {
  createdAt: string
}

export interface AdminUsersPage {
  users: AdminUserRow[]
  total: number
  page: number
  pageSize: number
}

/** 单个媒体类型（语音或视频）的月度通话时长额度。 */
export interface AdminCallQuotaMedia {
  limitMinutes: number
  unlimited: boolean
  usedSeconds: number
  remainingSeconds: number
}

/** 后台查看用户语音/视频通话时长（/admin/users/:id/call-quota）。 */
export interface AdminCallQuota {
  userId: number
  period: string
  siteLimitMinutes: number
  limitMinutes: number
  unlimited: boolean
  usedSeconds: number
  remainingSeconds: number
  voice: AdminCallQuotaMedia
  video: AdminCallQuotaMedia
  remainingTotalSeconds: number
  totalUnlimited: boolean
}

/** 后台「通话管理」里的一条连接（每个参与用户一行）。 */
export interface AdminCallConnection {
  callId: string
  mediaType: 'audio' | 'video' | string
  group: boolean
  convId: number
  userId: number
  userName: string
  peerId: number
  peerName: string
  fromUserId: number
  fromUserName: string
  toUserId: number
  toUserName: string
  protocol: 'udp' | 'tcp' | '' | string
  port: number
  candidateType: 'host' | 'srflx' | 'prflx' | 'relay' | '' | string
  relayKind: 'turn' | 'sfu' | 'none' | '' | string
  connectedAt: string
}

/** 后台用户列表筛选条件（空值表示不限） */
export interface AdminUserFilter {
  kw?: string
  role?: '' | 'user' | 'admin'
  status?: '' | 'active' | 'banned'
}

/** 在线更新：自动更新运行态（并入状态接口） */
export interface AdminAutoUpdateState {
  enabled: boolean
  available: boolean
  channel?: string // 自动更新跟随的更新通道（stable | beta）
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
  channel?: string // 更新通道：stable = 稳定版 | beta = 尝鲜版（预发行版）
  repo?: string // Release 托管仓库
  progress?: { percent: number; phase: string; bytes: number; total: number }
  auto: AdminAutoUpdateState
  /** 部署方式：source=systemd 托管 / binary=二进制裸机 / docker=Docker / none=未知 */
  deploy?: string
  /** 目录配置与部署快照 */
  settings?: AdminUpdateSettings
  /** GitHub 登录态 */
  github?: AdminGitHubState
  /** 开机自启（systemd 部署可开关） */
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
  binaryDir: string
  frontendDir: string
  binaryReady: boolean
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

/** 更新任务历史（持久化到 DATA_DIR/logs） */
export interface AdminUpdateJob {
  id: string
  trigger: 'manual' | 'auto'
  mode: string // 更新通道：stable | beta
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
  channel?: string // 本次检查使用的更新通道
  prerelease?: boolean // 命中的是否为预发行版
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
    host: string; port: string; user: string; from: string; hasPass: boolean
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
  /** 站点信息（改了即时生效；mediaDomains 为换行分隔字符串） */
  site: AdminSettingsSite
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
  call: { enabled: boolean; configured?: boolean }
  /** 直传失败是否允许回退服务器中转（默认 false；老后端不传时按关闭处理） */
  uploadRelayFallback?: boolean
  /** 端到端加密全局开关（老后端不传时按开启处理） */
  e2eeEnabled?: boolean
  /** 允许客户端把消息里这些域名解析成图片/视频/语音/音频的白名单（精确域名或 *.example.com） */
  mediaDomains?: string[]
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
/** 管理端读取/保存的站点设置：mediaDomains 是换行分隔的字符串（与公开接口 SiteConfig 的字符串数组不同）。 */
export interface AdminSettingsSite {
    name: string
    allowRegister: boolean
    maintenanceMode: boolean
    maintenanceMessage: string
    requireInviteCode: boolean
    requireEmailVerify: boolean
    /** 语音/视频通话开关（optional：老后端不传时保持默认） */
    callEnabled?: boolean
  /** 强制语音通话全部走 TURN 中继（测试/受限网络用） */
  callForceRelay?: boolean
  /** 额外配置的 STUN 服务器（逗号分隔，可多台） */
  callStunServers?: string
  /** 普通用户每月可用语音通话分钟数（默认 300；0 表示不限制） */
  callQuotaMinutes?: number
  /** 普通用户每月可用视频通话分钟数（默认 60；0 表示不限制） */
  callVideoQuotaMinutes?: number
  /** 语音凭据网关地址（签发 TURN 临时凭据）；留空用环境变量 */
  callVoiceGwUrl?: string
  /** 语音网关共享密钥：只写不读 */
  callVoiceGwSecret?: string
  /** 已配置网关密钥（前端提示「留空表示不修改」） */
  hasCallVoiceGwSecret?: boolean
  /** 静态 TURN 兜底地址／账号／密码（网关不可用时使用） */
  callTurnUrl?: string
  callTurnUser?: string
  callTurnPass?: string
  /** 已配置静态 TURN 密码（只写不读） */
  hasCallTurnPass?: boolean
  /** 视频通话 SFU 的 WebSocket 地址（如 wss://video.modern-chat.top/websocket）；留空则视频仍走 P2P */
  callSfuUrl?: string
  /** 端到端加密全局开关（仅管理端可改，默认开启） */
  e2eeEnabled?: boolean
  /** 媒体域名白名单（换行/逗号分隔，支持 *.example.com）；读取/保存都是字符串，公开接口才是字符串数组 */
  mediaDomains?: string
}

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
    host: string; port: string; user: string; from: string; pass?: string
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
  site: AdminSettingsSite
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

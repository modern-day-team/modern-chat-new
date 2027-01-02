import { ApiError, http, rawFetch } from '@/core/network/http'
import { pathOf } from './paths'
import type { AdminAuditsPage, AdminBootState, AdminCallConnection, AdminCallQuota, AdminGitHubState, AdminPluginsPage, AdminSettings, AdminSettingsPayload, AdminStats, AdminUpdateCheck, AdminUpdateJob, AdminUpdateLogWindow, AdminUpdateStatus, AdminUserDetail, AdminUserFilter, AdminUserRow, AdminUsersPage, BackupFile, InviteCode, MailTemplateItem, MailTemplateSyncItem, OwnerPending, OwnerStaff, OwnerTransfer, S3ProviderView, ServerPluginRow, StorageStats } from './types'
import type { AdminGroupDetail, AdminGroupListResp, AdminGroupMessagesResp } from '@/types/proto'

export const adminApi = {
  /** 概览统计 */
  stats: () => http.get<AdminStats>('/admin/stats'),
  /**
   * 通话服务器连接数（语音 / 视频通话中的人数）。
   * 带 `_` 时间戳查询参数：CDN 按 URL 缓存响应，曾把一次回源 301（证书/强制 HTTPS 事故）
   * 长期缓存，浏览器请求该路径直接 ERR_TOO_MANY_REDIRECTS；轮询接口每次用唯一 URL 绕过缓存。
   */
  callStats: () =>
    http.get<{ voice: number; video: number }>('/admin/call/stats', { _: Date.now() }),
  /** 批量断开通话：scope=all|audio|video，message 为管理员留言 */
  dropCalls: (scope: 'all' | 'audio' | 'video', message: string) =>
    http.post<{ ok: true; voice: number; video: number }>('/admin/call/drop', { scope, message }),
  /** 断开所有在线连接（WS + 语音 + 视频），客户端提示后自动重连 */
  disconnectAll: (message: string) =>
    http.post<{ ok: true; conns: number }>('/admin/disconnect-all', { message }),
  /** 当前全部通话连接（后台「通话管理」列表：对端、协议端口、候选与中转类型）；`_` 同上，绕开 CDN 缓存 */
  callConnections: () =>
    http.get<{ connections: AdminCallConnection[] }>('/admin/call/connections', {
      _: Date.now(),
    }),
  /** 断开单条通话连接（单聊整路 / 群聊移除该成员） */
  dropCallConnection: (callId: string, userId: number, message: string) =>
    http.post<{ ok: true }>('/admin/call/drop-conn', { callId, userId, message }),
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
  /** 查看用户语音/视频通话时长（已用 + 剩余 + 合计） */
  callQuota: (id: number) => http.get<{ quota: AdminCallQuota }>(`/admin/users/${id}/call-quota`),
  /** 调整用户通话时长上限：limitMinutes = 0 沿用站点默认、-1 不限、>0 单独上限；reset 清零已用 */
  setCallQuota: (id: number, payload: { limitMinutes?: number; reset?: boolean }) =>
    http.put<{ quota: AdminCallQuota }>(`/admin/users/${id}/call-quota`, payload),
  plugins: (page = 1, pageSize = 20) => http.get<AdminPluginsPage>('/admin/plugins', { page, pageSize }),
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
    http.post<{ ok: true; convId: number; messageId: number; recipients: number }>('/admin/announce', {
      content,
    }),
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
    }>(
      '/admin/settings',
      payload,
    ),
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
  testStorage: () => http.post<{ ok: true; provider: string; endpoint: string }>('/admin/settings/storage/test'),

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
  updateCheck: (channel?: string) =>
    http.get<AdminUpdateCheck>('/admin/update/check', channel ? { channel } : undefined),
  updateStart: (channel?: string) =>
    http.post<{ started: true }>('/admin/update/start', channel ? { channel } : {}),
  /** 更新通道偏好（stable=稳定版 / beta=尝鲜版预发行版，仅站长） */
  updateSetChannel: (channel: string) =>
    http.put<{ channel: string }>('/admin/update/channel', { channel }),
  /** 自动更新启停（跟随当前更新通道；启用需当前登录密码） */
  updateAutoEnable: (password: string) =>
    http.post<{ enabled: boolean }>('/admin/update/auto/enable', { password }),
  updateAutoDisable: () => http.post<{ enabled: boolean }>('/admin/update/auto/disable', {}),
  /** 日志窗口：before<=0 取最新；只回一页（默认 30 行） */
  updateLog: (before = 0, limit = 30) =>
    http.get<AdminUpdateLogWindow>('/admin/update/log', { before, limit }),
  updateJobs: (limit = 20) =>
    http.get<{ jobs: AdminUpdateJob[] }>('/admin/update/jobs', { limit }),
  updateJobLog: (id: string, before = 0, limit = 30) =>
    http.get<AdminUpdateLogWindow>(pathOf('/admin/update/jobs', [id, 'log']), { before, limit }),
  /** 开机自启（systemd 部署可开关；启用 / 关闭需当前登录密码） */
  updateBootSet: (enabled: boolean, password: string) =>
    http.put<{ ok: boolean; boot: AdminBootState }>('/admin/update/boot', { enabled, password }),
  /** GitHub 登录：返回授权页地址，前端 window.open 跳转 */
  updateGithubLogin: () => http.get<{ url: string; redirect: string }>('/admin/update/github/login'),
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
        if (!res.ok) throw new ApiError(res.status, typeof data.error === 'string' ? data.error : '安装失败')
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
        if (!res.ok) throw new ApiError(res.status, typeof data.error === 'string' ? data.error : 'WASM 上传失败')
        return data as unknown as ServerPluginRow
      }),
    toggle: (id: string | number, enabled: boolean) =>
      http.patch<ServerPluginRow>(`/admin/server-plugins/${encodeURIComponent(String(id))}`, { enabled }),
    remove: (id: string | number) =>
      http.delete<{ ok: true }>(pathOf('/admin/server-plugins', [id])),
  },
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

import { http } from '../http'
import { seg } from './paths'
import type { ConversationFile, InviteInfo, MessagesPage, Sticker } from './types'
import type { Conversation, ConversationMember, FavoriteItem, SearchHit } from '@/types/proto'

/** 个人表情库：表情文件走 upload(kind=sticker)，这里只维护收藏关系 */
export const stickerApi = {
  list: () => http.get<Sticker[]>('/stickers'),
  add: (url: string) => http.post<Sticker>('/stickers', { url }),
  remove: (id: number) => http.delete<{ ok: true }>('/stickers' + seg(id)),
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
  meta: (url: string, signal?: AbortSignal) => http.getAbortable<{ size: number }>('/upload/meta', { url }, signal),
  confirm: (body: { kind: string; key: string; size: number }) =>
    http.post<{ ok: boolean; url: string; size: number; contentType?: string }>('/upload/confirm', body),
}

export const convApi = {
  list: () => http.get<Conversation[]>('/conversations'),
  searchGroups: (kw: string) => http.get<Conversation[]>('/conversations/search', { kw }),
  createSingle: (toUserId: number) => http.post<Conversation>('/conversations/single', { toUserId }),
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
  read: (convId: number, upToId: number) => http.post<{ ok: true }>(`/conversations/${convId}/read`, { upToId }),
  rename: (convId: number, name: string) => http.patch<{ ok: true }>(`/conversations/${convId}`, { name }),
  /** 修改群头像；空串恢复默认头像 */
  setAvatar: (convId: number, avatar: string) =>
    http.put<{ ok: true }>(`/conversations/${convId}/avatar`, { avatar }),
  /** 群文件列表 / 记账 / 删除（文件本体走 upload(kind=file)） */
  files: (convId: number) => http.get<ConversationFile[]>(`/conversations/${convId}/files`),
  addFile: (convId: number, f: { name: string; url: string; size: number }) =>
    http.post<ConversationFile>(`/conversations/${convId}/files`, f),
  removeFile: (id: number) => http.delete<{ ok: true }>('/files' + seg(id)),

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
  remove: (convId: number) => http.delete<{ ok: true }>('/conversations' + seg(convId)),
  /** 清空我在该会话的聊天记录 */
  clear: (convId: number, upToId?: number) =>
    http.post<{ ok: true; clearedBeforeId: number }>(`/conversations/${convId}/clear`, { upToId }),
  /** 群全员禁言开关 */
  setMuteAll: (convId: number, muted: boolean) =>
    http.post<{ ok: true }>(`/conversations/${convId}/mute-all`, { muted }),
  kick: (convId: number, userId: number) => http.post<{ ok: true }>(`/conversations/${convId}/kick`, { userId }),
  /** 群主设置 / 取消管理员 */
  setAdmin: (convId: number, userId: number, admin: boolean) =>
    http.post<{ ok: true }>(`/conversations/${convId}/admin`, { userId, admin }),
  /** 禁言 / 解除禁言（minutes=0） */
  mute: (convId: number, userId: number, minutes: number) =>
    http.post<{ ok: true; mutedUntil?: string }>(`/conversations/${convId}/mute`, { userId, minutes }),
  transfer: (convId: number, userId: number) =>
    http.post<{ ok: true }>(`/conversations/${convId}/transfer`, { userId }),
  /** 仅自己删除：只从当前账号的聊天记录移除，对方仍可见 */
  deleteMessage: (convId: number, messageId: number) =>
    http.delete<{ ok: true }>('/conversations' + seg(convId) + '/messages' + seg(messageId)),
}

// ===== Web Push =====

export const pushApi = {
  /** 是否启用 + VAPID 公钥 */
  key: () => http.get<{ enabled: boolean; key: string }>('/push/key'),
  subscribe: (s: { endpoint: string; p256dh: string; auth: string }) =>
    http.post<{ ok: true }>('/push/subscribe', s),
  unsubscribe: (endpoint: string) =>
    http.delete<{ ok: true }>('/push/subscribe?endpoint=' + encodeURIComponent(endpoint)),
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
  getIdentity: () => http.get<{ backup: string; publicKey: string; registered: boolean }>('/e2ee/identity'),
  getIdentities: (userIds: number[]) =>
    http.get<{ identities: Record<string, string> }>(`/e2ee/identities?userIds=${userIds.join(',')}`),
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
  putConvKeys: (convId: number, fromPublicKey: string, keys: { toUserId: number; wrappedKey: string }[]) =>
    http.put<{ ok: true }>(`/e2ee/conversations/${convId}/keys`, { fromPublicKey, keys }),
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
  remove: (messageId: number) => http.delete<{ ok: true }>('/messages' + seg(messageId) + '/favorite'),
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

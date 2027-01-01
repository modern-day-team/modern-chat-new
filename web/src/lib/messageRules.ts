/**
 * 消息操作的前端规则判断（纯函数，便于回归测试）。
 *
 * 撤回时限原来在 MessagePane（右键菜单）与 MessageRow（行内「撤回」按钮）
 * 各写了一份完全相同的判断，任一处忘记跟随后台 recallMinutes 就会表现不一致；
 * 收敛到这里，两处共用同一口径。
 */
import type { Message } from '@/types/proto'

/**
 * 是否显示 / 允许「撤回」。
 * 仅自己的、已落库（id>0）、未撤回且在时限内的消息；recallMinutes=0 表示后台关闭撤回。
 * 只做前端提示，服务端仍会再校验一次。
 */
export function canRecallMessage(
  m: Message,
  currentUserId: number | undefined,
  recallMinutes: number,
  now = Date.now(),
): boolean {
  if (m.isRecalled || m.senderId !== currentUserId || m.id <= 0) return false
  if (recallMinutes <= 0) return false
  return now - new Date(m.createdAt).getTime() < recallMinutes * 60 * 1000
}

/** 从解密后的文本中识别 @ 成员 id（服务端对密文清空 mentions 时由客户端还原）。 */
export function detectMentionIds(
  text: string,
  members: Array<{ id: number; nickname: string }>,
): number[] {
  if (!text.includes('@')) return []
  const boundary = /[\p{L}\p{N}_]/u
  const ids: number[] = []
  for (const m of members) {
    const token = '@' + m.nickname
    if (!m.nickname) continue
    let from = 0
    let index = text.indexOf(token, from)
    while (index !== -1) {
      const next = text[index + token.length]
      // 昵称后必须是行尾或非字母数字边界，避免 @张三 误匹配 @张三丰
      if (next === undefined || !boundary.test(next)) {
        ids.push(m.id)
        break
      }
      from = index + 1
      index = text.indexOf(token, from)
    }
  }
  return ids
}

/** 媒体/文件消息的 msgType：正文是本站存储 URL，E2EE 会话下仍按明文直发。 */
export function isMediaMsgType(msgType: string): boolean {
  return (
    msgType === 'image' ||
    msgType === 'audio' ||
    msgType === 'sticker' ||
    msgType === 'video' ||
    msgType === 'file'
  )
}

/** 撤回提示在聊天记录里保留多久（3 分钟），到点整条移除。 */
export const RECALL_NOTICE_TTL = 3 * 60 * 1000

/**
 * 撤回提示当前是否仍应显示（列表消息过滤 / 搜索跳转定位共用）。
 * recalledAt 缺失的历史遗留数据按已过期处理。
 * 注意与 canRecallMessage 的时限不同：那是「能否发起撤回」（后台 recallMinutes 可配），
 * 这是「撤回提示展示多久」（固定 3 分钟），两者互不相干。
 */
export function recallNoticeVisible(m: Message, now = Date.now()): boolean {
  if (!m.isRecalled) return true
  if (!m.recalledAt) return false
  const at = new Date(m.recalledAt).getTime()
  return Number.isFinite(at) && now < at + RECALL_NOTICE_TTL
}

/** 撤回提示的到期时间戳（用于精确调度下一个定时器）；已过期或无时间返回 0。 */
export function recallNoticeDeadline(m: Message): number {
  if (!m.isRecalled || !m.recalledAt) return 0
  const at = new Date(m.recalledAt).getTime()
  return Number.isFinite(at) ? at + RECALL_NOTICE_TTL : 0
}

// ===== 通话记录消息（msgType=call） =====

/** 通话记录消息的内容快照（服务端写入，见 server/internal/ws/call_record.go）。 */
export interface CallRecord {
  /** 对方用户 id（相对发起方） */
  peerId: number
  /** 通话媒体类型 */
  mediaType: 'audio' | 'video'
  /** 通话时长（秒） */
  seconds: number
  /** 发起方显示名称（昵称优先；服务端不再写发起方 uid，旧记录可能没有该字段） */
  callerName: string
}

/**
 * 解析通话记录消息的 content。
 * 服务端写入的是 JSON；解析失败（历史数据 / 篡改）返回 null，由调用方回退到通用渲染。
 */
export function parseCallRecord(content: string | undefined | null): CallRecord | null {
  if (!content) return null
  let raw: unknown
  try {
    raw = JSON.parse(content)
  } catch {
    return null
  }
  if (!raw || typeof raw !== 'object') return null
  const v = raw as Record<string, unknown>
  const peerId = Number(v.peerId)
  const seconds = Number(v.seconds)
  if (!Number.isFinite(peerId) || peerId <= 0) return null
  if (!Number.isFinite(seconds) || seconds < 0) return null
  // callerName 是可选的展示字段：旧记录（含 callerId 的 JSON）与查不到用户名时都可能为空，
  // 不能因此丢弃整条记录；记录归属哪一侧由消息的 senderId（= 发起方）判定。
  const callerName = typeof v.callerName === 'string' ? v.callerName.trim() : ''
  return {
    peerId,
    mediaType: v.mediaType === 'video' ? 'video' : 'audio',
    seconds: Math.floor(seconds),
    callerName,
  }
}

/** 通话记录卡片的标题文案键：按记录里的 mediaType 区分语音 / 视频（此前一律显示「语音通话」）。 */
export function callRecordTitleKey(mediaType: CallRecord['mediaType'] | undefined | null): 'call.recordTitle' | 'call.recordTitleVideo' {
  return mediaType === 'video' ? 'call.recordTitleVideo' : 'call.recordTitle'
}

/**
 * 引用摘要的展示文本：与服务端 AttachReply 同一口径 —— 超过 60 个字符截断并加省略号。
 * 客户端解出引用正文的密文后用它生成摘要；旧数据里被截断过的密文解不开时改用本地明文。
 */
export function quotePreviewText(text: string): string {
  const chars = [...text]
  return chars.length > 60 ? `${chars.slice(0, 60).join('')}…` : text
}

/** 通话时长展示：mm:ss（超过 1 小时用 h:mm:ss）。 */
export function formatCallDuration(seconds: number): string {
  const total = Math.max(0, Math.floor(seconds))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
}

/**
 * 通话记录里「对方」的用户 id：
 *   - 呼出记录：对方就是记录里的 peerId（被叫）；
 *   - 呼入记录：对方是发起方（服务端把记录消息的 senderId 写成发起方），
 *     不能用 peerId —— 呼入记录的 peerId 是接收方、也就是当前用户自己。
 *     senderId 缺失（极端脏数据）时返回 null，由调用方回落到占位文案。
 */
export function callRecordCounterpartId(
  rec: CallRecord,
  senderId: number | undefined,
  outgoing: boolean,
): number | null {
  if (outgoing) return rec.peerId > 0 ? rec.peerId : null
  return typeof senderId === 'number' && senderId > 0 ? senderId : null
}

/**
 * 通话记录是否属于自己发起的：服务端把通话记录消息的 senderId 写成发起方，
 * 因此直接用「消息发送者是否是自己」判断（记录内容里已不再写 callerId）。
 * 只有发起方一侧才展示可点击「再次通话」的卡片流，接收方一侧同样能看到记录，
 * 但不重复提供入口（避免双方都点）。
 */
export function isOutgoingCallRecord(senderId: number | undefined, selfId: number | undefined): boolean {
  return !!selfId && senderId === selfId
}

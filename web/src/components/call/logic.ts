/**
 * 通话 UI 的纯逻辑：类型、帧过滤规则、时间格式化。
 * 不依赖 Vue / DOM，便于单测；CallOverlay 只负责把状态映射到这里。
 */
import type { ServerFrame } from '@/types/proto'

export type CallState = 'idle' | 'incoming' | 'connecting' | 'active' | 'ended'
export type MediaType = 'audio' | 'video'

export interface IceServer {
  /** ICE 服务器地址，可给多个；后端按 STUN/TURN 分组下发。 */
  urls: string | string[]
  username?: string
  credential?: string
}

/** 帧过滤所需的本地上下文。 */
export interface FrameFilterContext {
  callId: string
  state: CallState
  isCaller: boolean
  selfId: number
  hasPeerConnection: boolean
}

/** 是否是通话信令帧（其它帧一律忽略）。群聊群通话帧另走 GroupCallOverlay。 */
export function isCallFrame(frame: ServerFrame): boolean {
  return 'type' in frame && frame.type.startsWith('call.') && !frame.type.startsWith('call.group.')
}

/**
 * 判断一帧 call.* 是否应被当前通话处理。
 * 集中所有「callId + 角色 + 状态」规则，避免各分支漏判导致串话。
 */
export function shouldHandleFrame(frame: ServerFrame, ctx: FrameFilterContext): boolean {
  if (!isCallFrame(frame)) return false
  // 来电不需要当前 callId（空闲时才能收到）；其余帧必须属于当前通话
  if (frame.type !== 'call.incoming') {
    if (!ctx.callId || !('callId' in frame) || frame.callId !== ctx.callId) return false
  }
  switch (frame.type) {
    case 'call.incoming':
      // 只过滤自己的回环帧；空闲/占线状态由 handleFrame 处理（占线时要回绝来电）
      return !ctx.selfId || frame.fromUserId !== ctx.selfId
    case 'call.busy':
    case 'call.rejected':
    case 'call.ended':
      return true
    case 'call.accepted':
      // accepted 只发给主叫；主叫收到后在 SFU 模式下建立到 SFU 的连接
      return ctx.isCaller
    case 'call.sfu':
      // SFU 房间令牌：只要属于当前通话即可（主叫/被叫都会各收一枚）
      return true
    case 'call.switched':
    case 'call.diag':
    case 'call.peer-state':
      // 通话中切换媒体类型 / 对端摄像头状态：只要是当前通话即可（通话中处理）
      return true
    case 'call.offer':
      // offer 只发给被叫，且必须在 connecting（已接听）
      return !ctx.isCaller && ctx.state === 'connecting' && ctx.hasPeerConnection
    case 'call.answer':
      // answer 只发给主叫
      return ctx.isCaller && ctx.hasPeerConnection
    case 'call.ice':
      return ctx.hasPeerConnection
    default:
      return false
  }
}

/**
 * 安全解析经服务端原文转发的 JSON 字段（SDP / ICE candidate）。
 * 对端数据不可信：坏包返回 null，由调用方决定丢弃或结束通话，
 * 避免在 async 帧处理里抛未处理异常把会话卡死在连接中。
 */
export function safeParseJson<T>(raw: string | undefined): T | null {
  if (!raw) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

/**
 * call.ended 的呈现决策：是否展示「通话已结束」面板 + 错误提示文案 key。
 * 挂断/断线与主动挂断（finish）一致，短暂展示结束面板、不弹错误；
 * accepted-elsewhere 只终止响铃（通话并未结束），仅给专属提示；
 * 其余原因（timeout / error / …）面板 + 具体提示都给。
 */
export function endedPresentation(reason: string | undefined): { panel: boolean; toast: string | null } {
  if (reason === 'accepted-elsewhere') return { panel: false, toast: 'call.accepted-elsewhere' }
  if (reason === 'hangup' || reason === 'disconnect') return { panel: true, toast: null }
  // 管理员批量断开：提示文案由服务端紧跟着下发的 notice 帧承载（含管理员留言），
  // 这里用通用 key 兜底，避免显示原始 `call.admin`。
  if (reason === 'admin') return { panel: false, toast: null }
  return { panel: true, toast: reason ? `call.${reason}` : null }
}

/**
 * 秒 → mm:ss（通话时长）。
 *
 * 复用 `composables/format` 的唯一实现：旧实现在这里另写了一份 padStart，
 * 小数秒会渲染成 "00:59.6"，且与消息列表的时长口径不一致。
 */
export { formatDuration } from '@/composables/format'

/** 未知 mediaType 归一为 audio（与后端白名单一致）。 */
export function normalizeMediaType(value: string | undefined): MediaType {
  return value === 'video' ? 'video' : 'audio'
}

/**
 * 把 getUserMedia / enumerateDevices 的失败归类为 i18n key。
 *
 * 以前所有失败都笼统提示「无法访问麦克风与摄像头，请检查浏览器权限」，用户分不清
 * 是点了拒绝、设备不存在、被别的程序占用，还是站点被权限策略（Permissions-Policy）
 * 整体禁掉了。按 DOMException.name 区分后，提示才指向真正该做的操作。
 */
export type MediaErrorKey =
  | 'mediaErrDenied'
  | 'mediaErrNotFound'
  | 'mediaErrBusy'
  | 'mediaErrInsecure'
  | 'mediaErrUnsupported'
  | 'mediaErrUnknown'

export function classifyMediaError(err: unknown): MediaErrorKey {
  // 先按错误自身的 name 分类：拿到 DOMException 说明浏览器确实尝试过采集，
  // 失败原因就写在 name 里（与运行环境是否支持无关）。
  const name = (err as { name?: string } | null | undefined)?.name ?? ''
  if (name) {
    switch (name) {
      case 'NotAllowedError':
      case 'PermissionDeniedError':
      case 'SecurityError':
        return 'mediaErrDenied'
      case 'NotFoundError':
      case 'DevicesNotFoundError':
        return 'mediaErrNotFound'
      case 'NotReadableError':
      case 'TrackStartError':
      case 'AbortError':
        return 'mediaErrBusy'
      case 'OverconstrainedError':
      case 'TypeError':
        return 'mediaErrNotFound'
      case 'NotSupportedError':
        return 'mediaErrUnsupported'
      default:
        return 'mediaErrUnknown'
    }
  }
  // 拿不到具体错误时才看运行环境：
  // 非安全上下文（http:// 且非 localhost）下 navigator.mediaDevices 直接是 undefined。
  if (typeof navigator !== 'undefined' && !navigator.mediaDevices?.getUserMedia) {
    return typeof window !== 'undefined' && window.isSecureContext === false
      ? 'mediaErrInsecure'
      : 'mediaErrUnsupported'
  }
  return 'mediaErrUnknown'
}

// ===== 通话路线（内网直连 / P2P / 服务器中转） =====

/**
 * 通话当前使用的连接路线。
 * - lan：双方在同一内网（host candidate 直连）
 * - p2p：经 NAT 穿透后的公网直连（srflx / prflx）
 * - relay：走 TURN 服务器中转（relay candidate）
 */
export type CallRoute = 'lan' | 'p2p' | 'relay'

/**
 * 由一对本地/远端 candidate 的类型推导路线。
 *
 * WebRTC 选中的 candidate pair 里，本地与远端各自的 candidateType 为
 * host / srflx / prflx / relay 之一。两端都是 host 才是内网直连；任一端是 relay
 * 说明数据要经 TURN 中转；其余（srflx / prflx）是 P2P 直连。
 *
 * 参数为 null/undefined（还没拿到 stats 或候选对尚未选出）时返回 null，调用方不显示。
 */
export function classifyRoute(
  localType: string | null | undefined,
  remoteType: string | null | undefined,
): CallRoute | null {
  const l = (localType ?? '').toLowerCase()
  const r = (remoteType ?? '').toLowerCase()
  if (!l || !r) return null
  if (l === 'relay' || r === 'relay') return 'relay'
  if (l === 'host' && r === 'host') return 'lan'
  return 'p2p'
}

/** 路线对应的 i18n key（call.routeLan / routeP2p / routeRelay）。 */
export function routeLabelKey(route: CallRoute | null): string | null {
  if (!route) return null
  if (route === 'lan') return 'call.routeLan'
  if (route === 'relay') return 'call.routeRelay'
  return 'call.routeP2p'
}

/**
 * 从 RTCPeerConnection 统计（getStats 的原始报告）中推导当前媒体连接的传输信息：
 * 协议（udp/tcp）、本地端口、候选类型（host/srflx/relay）、以及中转类型
 * （candidateType=relay 时为 turn，否则 none；SFU 模式由调用方另传）。
 * 取不到选中候选对时返回 null（调用方不上报，等服务端过期后不展示旧数据）。
 */
export interface CallTransportInfo {
  protocol: 'udp' | 'tcp' | ''
  port: number
  candidateType: 'host' | 'srflx' | 'prflx' | 'relay' | ''
  relayKind: 'turn' | 'sfu' | 'none' | ''
}

/** getStats 报告的宽松视图：字段逐个用 typeof 校验后再取值（不依赖 any）。 */
interface StatRecord {
  id?: unknown
  type?: unknown
  localId?: unknown
  remoteId?: unknown
  state?: unknown
  nominated?: unknown
  selectedCandidatePairId?: unknown
  candidateType?: unknown
  protocol?: unknown
  port?: unknown
}

function toStatRecord(v: unknown): StatRecord | null {
  return typeof v === 'object' && v !== null ? (v as StatRecord) : null
}

export function classifyTransport(stats: Iterable<unknown>): CallTransportInfo | null {
  let pairId: string | null = null
  const pairs: Record<string, StatRecord> = {}
  const cands: Record<string, StatRecord> = {}
  for (const raw of stats) {
    // RTCStatsReport 是 maplike：for...of 产出 [id, report] 元组；直接传报告数组时是报告本身。
    const report = toStatRecord(Array.isArray(raw) ? raw[1] : raw)
    if (!report || typeof report.type !== 'string') continue
    const id = typeof report.id === 'string' ? report.id : ''
    if (report.type === 'transport') {
      if (typeof report.selectedCandidatePairId === 'string' && report.selectedCandidatePairId) {
        pairId = report.selectedCandidatePairId
      }
    } else if (report.type === 'candidate-pair' && id) {
      pairs[id] = report
      if (!pairId && (report.nominated === true || report.state === 'succeeded')) pairId = id
    } else if ((report.type === 'local-candidate' || report.type === 'remote-candidate') && id) {
      cands[id] = report
    }
  }
  if (!pairId) return null
  const pair = pairs[pairId]
  if (!pair) return null
  const localId = typeof pair.localId === 'string' ? pair.localId : ''
  const remoteId = typeof pair.remoteId === 'string' ? pair.remoteId : ''
  const local = localId ? cands[localId] : undefined
  const remote = remoteId ? cands[remoteId] : undefined
  if (!local) return null
  const ct = typeof local.candidateType === 'string' ? local.candidateType.toLowerCase() : ''
  const candidateType: CallTransportInfo['candidateType'] =
    ct === 'host' || ct === 'srflx' || ct === 'prflx' || ct === 'relay' ? ct : ''
  const proto = typeof local.protocol === 'string' ? local.protocol.toLowerCase() : ''
  const protocol: CallTransportInfo['protocol'] = proto === 'tcp' ? 'tcp' : proto === 'udp' ? 'udp' : ''
  const remoteType = typeof remote?.candidateType === 'string' ? remote.candidateType.toLowerCase() : ''
  const isRelay = candidateType === 'relay' || remoteType === 'relay'
  return {
    protocol,
    port: typeof local.port === 'number' ? local.port : 0,
    candidateType,
    relayKind: isRelay ? 'turn' : 'none',
  }
}

// ===== 强制中继不可用（拿不到 TURN 凭据）的原因码 =====

/** 服务端 /api/call/config 在开启强制中继但拿不到 TURN 时下发的 forceRelayReason 取值。 */
export const RELAY_BLOCK_REASONS = [
  'turn_not_configured',
  'voicegw_config_incomplete',
  'voicegw_unreachable',
  'voicegw_timeout',
  'voicegw_rejected',
  'voicegw_server_error',
  'voicegw_bad_response',
  'voicegw_failed',
  'turn_config_incomplete',
  'config_unreachable',
] as const

/**
 * 原因码 → i18n key（call.relayBlockReason_<code>）；未知/缺失回落到 relayBlockReason_unknown，
 * 保证界面永远能给出具体原因而不是笼统提示。
 */
export function relayBlockReasonKey(code: string | undefined | null): string {
  const c = typeof code === 'string' ? code.trim() : ''
  if ((RELAY_BLOCK_REASONS as readonly string[]).includes(c)) return `call.relayBlockReason_${c}`
  return 'call.relayBlockReason_unknown'
}

/** 拼出「强制中继不可用」的完整 i18n key 对（文案模板 + 原因），供两个通话浮窗复用。 */
export function relayBlockedMessage(code: string | undefined | null): { template: 'call.relayBlocked'; reasonKey: string } {
  return { template: 'call.relayBlocked', reasonKey: relayBlockReasonKey(code) }
}

// ===== 服务器中转（SFU）连接失败重试与责任判定 =====

/** 中转连接失败的原因码（随 call.diag 在两端之间传递，显示时再按各自语言翻译）。 */
export type RelayFailReason = 'ws' | 'ice' | 'sdp' | 'timeout' | 'unknown'

export function normalizeRelayReason(code: string | undefined | null): RelayFailReason {
  return code === 'ws' || code === 'ice' || code === 'sdp' || code === 'timeout' ? code : 'unknown'
}

/** 原因码 → i18n key。 */
export function relayReasonKey(code: string | undefined | null): string {
  const c = normalizeRelayReason(code)
  if (c === 'unknown') return 'call.relayReasonUnknown'
  return `call.relayReason_${c}`
}

/** 一端在中转连接 10 次失败后的诊断信息（双方互换后用于判定问题出在哪一方）。 */
export interface RelayDiag {
  hasRelay?: boolean
  relayMs?: number
  score?: number
  reason?: string
}

export interface RelayFailureVerdict {
  /** 判定有问题的一方：self = 本端，peer = 对端。 */
  culprit: 'self' | 'peer'
  /** 问题一方的失败原因码（两端据此翻译成各自语言的「具体原因」）。 */
  reason: string
}

/**
 * 双方用同一规则判定「问题出在哪一方」，保证两端结论一致：
 * 1. 拿不到 TURN 中继候选的一方明显有问题（hasRelay=false 得分最低）；
 * 2. 都拿到中继时，中继候选探测耗时更久的一方更可疑（得分更低）；
 * 3. 分数相同或缺少对端诊断时用用户 id 做稳定兜底（id 小的一方被认为有问题），
 *    两端算出的 culprit 必然互补一致。
 */
export function resolveRelayFailure(
  self: RelayDiag,
  peer: RelayDiag | null | undefined,
  selfId: number,
  peerId: number,
): RelayFailureVerdict {
  const scoreOf = (d: RelayDiag | null | undefined): number | null => {
    if (!d) return null
    // 显式健康分优先（已成功接通的一侧直接上报最高分，确保不会被判成问题方）
    if (typeof d.score === 'number' && d.score > 0) return d.score
    const base = d.hasRelay === false ? -1000 : 1000
    const ms = typeof d.relayMs === 'number' && d.relayMs > 0 ? Math.min(d.relayMs, 10000) : 0
    return base - ms
  }
  const selfScore = scoreOf(self)
  const peerScore = scoreOf(peer)
  let culprit: 'self' | 'peer'
  if (selfScore === null) culprit = 'self'
  else if (peerScore === null) culprit = self.hasRelay === false ? 'self' : 'peer'
  else if (selfScore !== peerScore) culprit = selfScore < peerScore ? 'self' : 'peer'
  else culprit = selfId > 0 && peerId > 0 ? (selfId <= peerId ? 'self' : 'peer') : 'self'
  const culpritDiag = culprit === 'self' ? self : peer
  const reason = normalizeRelayReason(culpritDiag?.reason || self.reason || peer?.reason)
  return { culprit, reason }
}

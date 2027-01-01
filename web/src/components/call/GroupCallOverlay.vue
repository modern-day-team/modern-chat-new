<script setup lang="ts">
/**
 * 群聊语音通话（WebRTC mesh）。
 *
 * 拓扑：每个成员与其它成员各建一条 RTCPeerConnection（mesh）；服务端只在
 * call.group.* 帧上做成员快照与定向信令转发，不碰媒体流。
 *
 * 路线策略（按优先级）：
 *   1. 内网直连（host candidate）：同网段直接通，延迟最低；
 *   2. P2P（srflx / 公网直连）：经 STUN 反射后双方直连；
 *   3. TURN 中继：上面都不通时走服务器中转。
 * 只要**任何一个成员**无法走 P2P（其连接落到 relay，或连接失败），
 * 本端就把与**所有成员**的连接切到 relay 强制中继——保证群内互通。
 */
import { uuid } from '@/core/network/uuid'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  CallOffIcon, MicrophoneIcon, SoundMuteIcon,
} from '@/components/ui/icons'
import UiButton from '@/components/ui/UiButton.vue'
import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { http } from '@/core/network/http'
import { useAppI18n } from '@/composables/useAppI18n'
import { useFloatingWindow, type FloatingRect, type FloatingMinSize } from '@/composables/useFloatingWindow'
import { useCallWindowTarget } from '@/composables/useCallWindowTarget'
import { useConversationsStore } from '@/stores/conversations'
import { useGroupCallStore } from '@/stores/groupCall'
import { usePrefsStore } from '@/stores/prefs'
import UiDialog from '@/components/ui/UiDialog.vue'
import { UsergroupIcon } from '@/components/ui/icons'
import type { ClientFrame, ServerFrame } from '@/types/proto'
import { classifyMediaError, classifyRoute, classifyTransport, relayBlockedMessage, routeLabelKey, type IceServer } from './logic'

interface GroupMember {
  userId: number
  nickname: string
  avatar?: string
}

const props = defineProps<{
  send: (frame: ClientFrame) => boolean
  selfId: number
}>()
const emit = defineEmits<{ error: [message: string] }>()
const { t } = useAppI18n()
const groupCallStore = useGroupCallStore()
const prefs = usePrefsStore()

// ===== 群通话浮窗几何：可拖动 + 四角可调（语音最小 340x150）=====
const GROUP_RECT_KEY = 'mc_group_call_rect'
function readGroupRect(): FloatingRect | null {
  try {
    const raw = JSON.parse(localStorage.getItem(GROUP_RECT_KEY) ?? 'null') as Partial<FloatingRect> | null
    if (!raw || typeof raw.x !== 'number' || typeof raw.y !== 'number' || typeof raw.w !== 'number' || typeof raw.h !== 'number') return null
    return { x: raw.x, y: raw.y, w: raw.w, h: raw.h }
  } catch {
    return null
  }
}
const groupFloatingMin = computed<FloatingMinSize>(() => ({ w: 340, h: 150 }))
const groupFloating = useFloatingWindow(groupFloatingMin, ref(readGroupRect()), (r) => {
  try { localStorage.setItem(GROUP_RECT_KEY, JSON.stringify(r)) } catch { /* ignore */ }
})

/** 通话状态：idle 未开始 / active 已加入 */
const active = ref(false)
const callId = ref('')
const convId = ref(0)
// 浮窗几何初始化（通话开始时）与通话窗口目标（页面上 / 独立窗口）
watch(active, (on) => { if (on) groupFloating.init() })
const groupWindow = useCallWindowTarget(computed(() => prefs.callWindowMode), { width: 360, height: 260 }, active)
const members = ref<GroupMember[]>([])
const elapsed = ref(0)
const micOn = ref(true)
const relayOnly = ref(false)
const iceServers = ref<IceServer[]>([])
const forceRelay = ref(false)
const localStream = ref<MediaStream | null>(null)
/** 远端音频元素池：每个远端成员一个隐藏 audio（WebAudio 不做混音，直接多路播放） */
const audioEls = ref<Record<number, HTMLAudioElement | null>>({})

/** 每个成员的 RTCPeerConnection；key 为对方 userId */
const peers = new Map<number, RTCPeerConnection>()
/** 已经发起过 offer 的成员：避免重复 offer 造成协商冲突 */
const offered = new Set<number>()
/** 已收到但 PC 尚未就绪的远端 ICE（按 userId 分组暂存） */
const pendingIce = new Map<number, RTCIceCandidateInit[]>()
let elapsedTimer: ReturnType<typeof setInterval> | null = null
let quotaTimer: ReturnType<typeof setInterval> | null = null
const quotaRemaining = ref<number | null>(null)
let quotaWarned30 = false
let quotaReportTimer: ReturnType<typeof setInterval> | null = null
let starting = false
// 群通话路线：每条 mesh 连接的路线（内网直连 / P2P / 服务器中转）；汇总后显示最差的一条
const routeByPeer = ref<Record<number, 'lan' | 'p2p' | 'relay'>>({})
let routeTimer: ReturnType<typeof setInterval> | null = null

const otherMembers = computed(() => members.value.filter((m) => m.userId !== props.selfId))
const memberCount = computed(() => members.value.length)

// ===== 邀请群成员加入当前群通话 =====
const inviteVisible = ref(false)
const convStore = useConversationsStore()
const inviteCandidates = computed(() => {
  if (!convId.value) return []
  const inCall = new Set(members.value.map((m) => m.userId))
  const list = convStore.membersByConv[convId.value] ?? []
  return list
    .filter((m) => m.userId !== props.selfId && !inCall.has(m.userId))
    .map((m) => ({ id: m.userId, name: m.user?.nickname || m.user?.username || `用户 ${m.userId}` }))
})
function inviteMember(userId: number, name: string) {
  if (!callId.value || !userId) return
  post({ type: 'call.group.invite', callId: callId.value, toUserId: userId })
  inviteVisible.value = false
  emit('error', t('call.groupInviteSent', { name }))
}

// 浮窗常驻显示剩余时长（限时用户）：剩余 ≤ 10 分钟高亮。
const quotaLeftSeconds = computed(() =>
  quotaRemaining.value === null ? null : Math.max(0, quotaRemaining.value - elapsed.value),
)
const showQuotaCountdown = computed(() => active.value && quotaLeftSeconds.value !== null)
const quotaNear = computed(() => {
  const l = quotaLeftSeconds.value
  return l !== null && l <= 600
})
const quotaText = computed(() => {
  const l = quotaLeftSeconds.value ?? 0
  const m = Math.floor(l / 60)
  return `${m}:${String(l % 60).padStart(2, '0')}`
})
// 群通话状态同步到共享 store：message pane 顶部显示「正在进行语音通话——N人」。
watch(
  [active, convId, memberCount],
  ([isActive, cid, n]) => {
    if (isActive && cid) groupCallStore.setActive(cid, n)
    else groupCallStore.clearActive()
  },
  { immediate: true },
)

const statusText = computed(() => {
  if (!active.value) return ''
  if (memberCount.value <= 1) return t('call.groupWaiting')
  return `${t('call.groupMembers', { n: memberCount.value })} | ${formatDuration(elapsed.value)}`
})

const relayHint = computed(() => {
  if (!active.value || !relayOnly.value) return ''
  return otherMembers.value.length > 1 ? t('call.groupRelayAll') : t('call.groupRelay')
})

/** 群通话整体路线：取所有已连接成员里「最差」的一条（relay > p2p > lan）。 */
const groupRoute = computed<'lan' | 'p2p' | 'relay' | null>(() => {
  const rs = Object.values(routeByPeer.value)
  if (!rs.length) return null
  if (rs.includes('relay')) return 'relay'
  if (rs.includes('p2p')) return 'p2p'
  return 'lan'
})
const groupRouteText = computed(() => {
  const key = routeLabelKey(groupRoute.value)
  return key ? t(key as 'call.routeLan') : ''
})

function formatDuration(sec: number): string {
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return String(m).padStart(2, '0') + ':' + String(s).padStart(2, '0')
}

/**
 * 刷新每条 mesh 连接的路线：读 pc.getStats() 的 selected candidate pair，
 * 两端 candidateType 推导 内网直连 / P2P / 服务器中转。
 */
async function refreshGroupRoutes() {
  const next: Record<number, 'lan' | 'p2p' | 'relay'> = {}
  // 群聊是 mesh：本人对每个成员各有一条连接。后台「通话管理」按用户一行展示，
  // 这里把本人的多条连接聚合成一条上报（优先取最差路线的那条：relay > p2p > lan）。
  let transportPick: { protocol: 'udp' | 'tcp' | ''; port: number; candidateType: 'host' | 'srflx' | 'prflx' | 'relay' | ''; relayKind: 'turn' | 'none' } | null = null
  let transportWorst = -1
  for (const [uid, pc] of peers) {
    try {
      const stats = await pc.getStats()
      let pairId: string | null = null
      const pairs: Record<string, { localId?: string; remoteId?: string; state?: string; nominated?: boolean }> = {}
      const cands: Record<string, { candidateType?: string }> = {}
      stats.forEach((report: { id: string; type: string; [k: string]: unknown }) => {
        if (report.type === 'transport') {
          const sel = report.selectedCandidatePairId
          if (typeof sel === 'string' && sel) pairId = sel
        } else if (report.type === 'candidate-pair') {
          pairs[report.id] = report as never
          if (!pairId && (report.nominated === true || report.state === 'succeeded')) pairId = report.id
        } else if (report.type === 'local-candidate' || report.type === 'remote-candidate') {
          cands[report.id] = report as never
        }
      })
      if (!pairId) continue
      const pair = pairs[pairId]
      const local = pair?.localId ? cands[pair.localId] : undefined
      const remote = pair?.remoteId ? cands[pair.remoteId] : undefined
      const r = classifyRoute(local?.candidateType, remote?.candidateType)
      if (r) next[uid] = r
      const t = classifyTransport(stats)
      if (t) {
        const rank = r === 'relay' ? 2 : r === 'p2p' ? 1 : 0
        if (rank > transportWorst) {
          transportWorst = rank
          transportPick = { protocol: t.protocol, port: t.port, candidateType: t.candidateType, relayKind: t.relayKind === 'turn' ? 'turn' : 'none' }
        }
      }
    } catch {
      // 单个连接取 stats 失败不影响其它成员
    }
  }
  routeByPeer.value = next
  if (transportPick && active.value && callId.value) {
    post({ type: 'call.transport', callId: callId.value, ...transportPick })
  }
}

function startGroupRoutePolling() {
  stopGroupRoutePolling()
  void refreshGroupRoutes()
  routeTimer = setInterval(() => { void refreshGroupRoutes() }, 3000)
}

function stopGroupRoutePolling() {
  if (routeTimer) { clearInterval(routeTimer); routeTimer = null }
}

function post(frame: ClientFrame): boolean {
  const ok = props.send(frame)
  if (!ok) emit('error', t('chat.reconnecting'))
  return ok
}

function toUrls(urls: string | string[] | undefined): string[] {
  if (!urls) return []
  return Array.isArray(urls) ? urls : [urls]
}

/** 测量单个 STUN 地址的 ICE 收集耗时，返回毫秒；超时返回 timeoutMs。 */
function measureStunLatency(url: string, timeoutMs = 3000): Promise<number> {
  return new Promise((resolve) => {
    let done = false
    const finish = (ms: number) => {
      if (done) return
      done = true
      clearTimeout(timer)
      try {
        probe.close()
      } catch {
        // 忽略关闭异常
      }
      resolve(ms)
    }
    const probe = new RTCPeerConnection({ iceServers: [{ urls: url }] })
    const timer = setTimeout(() => finish(timeoutMs), timeoutMs)
    const started = Date.now()
    probe.addEventListener('icegatheringstatechange', () => {
      if (probe.iceGatheringState === 'complete') finish(Date.now() - started)
    })
    probe.addEventListener('icecandidate', (e) => {
      if (!e.candidate) finish(Date.now() - started)
    })
    try {
      probe.createDataChannel('probe')
      probe.createOffer().then((o) => probe.setLocalDescription(o)).catch(() => finish(timeoutMs))
    } catch {
      finish(timeoutMs)
    }
  })
}

/** 多台 STUN 时选延迟最低的一台；只有一台时不测速直接用。 */
async function pickFastestStun(urls: string[]): Promise<string[]> {
  if (urls.length <= 1) return urls
  const results = await Promise.all(
    urls.map(async (url) => ({ url, ms: await measureStunLatency(url) })),
  )
  results.sort((a, b) => a.ms - b.ms)
  return results[0] ? [results[0].url] : urls
}

/**
 * 加载 ICE / TURN 配置。返回 false 表示强制中继开启但拿不到 TURN：
 * 此时不回退直连/P2P，直接按具体原因提示并取消本次群通话（调用方负责收尾）。
 */
/**
 * 加载 ICE / TURN 配置（群聊为 mesh P2P，没有 SFU 回落）。
 * - 网络/网关瞬时故障时静默重试几次，重试期间不提示；
 * - 重试后仍不可用（强制中继拿不到 TURN，或接口彻底不可达）：按具体原因提示并返回 false
 *   取消本次群通话，不再静默回退直连/P2P（fail-closed）。
 */
async function loadIceConfig(): Promise<boolean> {
  if (iceServers.value.length) return true
  const CONFIG_MAX_ATTEMPTS = 4
  const CONFIG_RETRY_BASE_MS = 300
  const CONFIG_RETRY_BUDGET_MS = 5000
  const started = Date.now()
  let lastKind: 'net' | 'relay' | '' = ''
  let relayReason = ''
  for (let attempt = 1; attempt <= CONFIG_MAX_ATTEMPTS; attempt += 1) {
    let data: {
      iceServers?: IceServer[]
      forceRelay?: boolean
      forceRelayUnavailable?: boolean
      forceRelayReason?: string
    }
    try {
      data = await http.get('/call/config')
    } catch {
      lastKind = 'net'
      if (attempt < CONFIG_MAX_ATTEMPTS && Date.now() - started < CONFIG_RETRY_BUDGET_MS) {
        await new Promise((resolve) => setTimeout(resolve, CONFIG_RETRY_BASE_MS * attempt))
        continue
      }
      break
    }
    lastKind = ''
    if (data.forceRelayUnavailable) {
      lastKind = 'relay'
      relayReason = typeof data.forceRelayReason === 'string' ? data.forceRelayReason : ''
      if (attempt < CONFIG_MAX_ATTEMPTS && Date.now() - started < CONFIG_RETRY_BUDGET_MS) {
        await new Promise((resolve) => setTimeout(resolve, CONFIG_RETRY_BASE_MS * attempt))
        continue
      }
      break
    }
    iceServers.value = data.iceServers ?? []
    // 后端只在 TURN 凭据可用时才下发 forceRelay；被降级说明开了强制中继但 TURN 配不通。
    forceRelay.value = data.forceRelay === true
    const stunUrls = (data.iceServers ?? [])
      .flatMap((s) => toUrls(s.urls))
      .filter((u) => u.startsWith('stun:'))
    const fastest = await pickFastestStun(stunUrls)
    if (fastest.length) {
      iceServers.value = iceServers.value.map((s) => {
        const keep = toUrls(s.urls).filter((u) => !u.startsWith('stun:'))
        return { ...s, urls: [...keep, ...fastest] }
      })
    }
    return true
  }
  iceServers.value = []
  forceRelay.value = false
  const reasonCode = lastKind === 'relay' ? relayReason || 'turn_not_configured' : 'config_unreachable'
  const msg = relayBlockedMessage(reasonCode)
  emit('error', t(msg.template, { reason: t(msg.reasonKey as 'call.relayBlockReason_unknown') }))
  return false
}

/** 远端音轨绑到隐藏 audio；同一个成员只绑一次（重复 ontrack 覆盖即可）。 */
function bindRemoteAudio(userId: number, stream: MediaStream) {
  const el = audioEls.value[userId]
  if (el) el.srcObject = stream
}

function createPeer(userId: number): RTCPeerConnection | null {
  if (peers.has(userId)) return peers.get(userId)!
  if (typeof RTCPeerConnection === 'undefined') {
    emit('error', t('call.unsupported'))
    return null
  }
  const pc = new RTCPeerConnection({
    iceServers: iceServers.value,
    // 后台「强制全部走中继」或本次通话已降级为中继时，ICE 只收集 relay candidate。
    ...(forceRelay.value || relayOnly.value ? { iceTransportPolicy: 'relay' as RTCIceTransportPolicy } : {}),
  })
  peers.set(userId, pc)

  pc.onicecandidate = (e) => {
    if (e.candidate && active.value) {
      post({ type: 'call.group.cand', callId: callId.value, toUserId: userId, candidate: JSON.stringify(e.candidate) })
    }
  }
  pc.ontrack = (e) => {
    const stream = e.streams[0] ?? new MediaStream([e.track])
    bindRemoteAudio(userId, stream)
  }
  pc.onconnectionstatechange = () => {
    const st = pc.connectionState
    if (st === 'connected') {
      // 连接已建立：撤销该成员可能残留的 ICE 暂存
      pendingIce.delete(userId)
    } else if (st === 'failed') {
      // 该成员直连失败：请求全员切中继（服务端广播 call.group.relay）
      if (!relayOnly.value) {
        relayOnly.value = true
        post({ type: 'call.group.relay', callId: callId.value })
        applyForceRelayToAll()
      }
    }
  }
  // 双端都可能发 offer：约定「userId 较小的一方发起 offer」，避免 offer 冲突。
  pc.onnegotiationneeded = () => {
    // negotiation needed 仅由 addTrack 触发；连接流程由 state 事件显式驱动
  }
  return pc
}

/** 是否由本端向 userId 发起 offer（确定性规则：小 ID 发起）。 */
function isOfferer(userId: number): boolean {
  return props.selfId < userId
}

/** 把已有连接全部切到 relay（某个成员直连失败 / 收到全员中继广播时调用）。 */
function applyForceRelayToAll() {
  // relayOnly 是「本次通话降级为中继」；forceRelay 是后台配置（站长强制全部走中继）。
  // 二者都要影响新建连接的策略，但 forceRelay 不能被本次降级永久改写。
  relayOnly.value = true
  offered.clear()
  for (const [uid, pc] of peers) {
    try { pc.close() } catch { /* ignore */ }
    peers.delete(uid)
    pendingIce.delete(uid)
  }
  // 仅由 offer 发起方重新建连，另一方等待新的 offer
  for (const m of otherMembers.value) {
    if (isOfferer(m.userId)) void offerToMember(m.userId)
  }
}

/** 向某个成员发起 offer（本端是 offer 发起方时）。 */
async function offerToMember(userId: number) {
  if (offered.has(userId)) return
  offered.add(userId)
  const pc = createPeer(userId)
  if (!pc) return
  if (localStream.value) {
    for (const track of localStream.value.getTracks()) {
      // 避免重复 addTrack 抛错（重连后重建的 PC 是干净的）
      const sender = pc.getSenders().find((s) => s.track === track)
      if (!sender) pc.addTrack(track, localStream.value)
    }
  }
  const offer = await pc.createOffer()
  await pc.setLocalDescription(offer)
  post({ type: 'call.group.offer', callId: callId.value, toUserId: userId, sdp: JSON.stringify(offer) })
}

function cleanup() {
  if (elapsedTimer) { clearInterval(elapsedTimer); elapsedTimer = null }
  if (quotaTimer) { clearInterval(quotaTimer); quotaTimer = null }
  if (quotaReportTimer) { clearInterval(quotaReportTimer); quotaReportTimer = null }
  reportUsageTick()
  quotaWarned30 = false
  quotaReported = 0
  stopGroupRoutePolling()
  routeByPeer.value = {}
  localStream.value?.getTracks().forEach((t) => t.stop())
  localStream.value = null
  for (const pc of peers.values()) {
    try { pc.close() } catch { /* ignore */ }
  }
  peers.clear()
  offered.clear()
  pendingIce.clear()
  for (const el of Object.values(audioEls.value)) {
    if (el) el.srcObject = null
  }
  audioEls.value = {}
  micOn.value = true
  relayOnly.value = false
  elapsed.value = 0
  quotaRemaining.value = null
}

/** 离开通话（主动退出）。 */
function leave() {
  if (!active.value) return
  post({ type: 'call.group.leave', callId: callId.value })
  cleanup()
  active.value = false
  callId.value = ''
  convId.value = 0
  members.value = []
}

/** 发起/加入群语音通话（由群聊入口调用）。 */
async function startGroupCall(targetConvId: number) {
  if (active.value || starting) return
  starting = true
  try {
    // 必须在用户手势内先申请麦克风：iOS Safari 与部分安卓浏览器在 await 网络请求后
    // 手势失效，再调 getUserMedia 会被直接拒绝（NotAllowedError）。
    try {
      if (!navigator.mediaDevices?.getUserMedia) {
        throw new DOMException('unsupported', 'NotSupportedError')
      }
      localStream.value = await navigator.mediaDevices.getUserMedia({ audio: true, video: false })
    } catch (err) {
      emit('error', t(`call.${classifyMediaError(err)}` as 'call.micDenied'))
      return
    }
    // 强制中继不可用：已提示具体原因并取消本次群通话（不回退直连/P2P）
    if (!(await loadIceConfig())) {
      cleanup()
      return
    }
    callId.value = uuid()
    convId.value = targetConvId
    members.value = [{ userId: props.selfId, nickname: '', avatar: '' }]
    active.value = true
    if (!post({ type: 'call.group.join', callId: callId.value, convId: targetConvId, mediaType: 'audio' })) {
      cleanup()
      active.value = false
      callId.value = ''
      return
    }
    elapsedTimer = setInterval(() => { elapsed.value += 1 }, 1000)
    void loadQuota()
    quotaTimer = setInterval(() => { checkQuota() }, 1000)
    quotaReportTimer = setInterval(reportUsageTick, 15_000)
    startGroupRoutePolling()
  } finally {
    starting = false
  }
}

async function loadQuota() {
  try {
    const data = await http.get<{
      exempt?: boolean
      voice?: { remainingSeconds: number; unlimited: boolean }
      remainingSeconds?: number
    }>('/call/quota')
    // 群语音通话走 voice 维度；unlimited 或豁免时表示不限时长。
    if (data.exempt || !data.voice || data.voice.unlimited) {
      quotaRemaining.value = null
    } else {
      quotaRemaining.value = data.voice.remainingSeconds
    }
  } catch {
    quotaRemaining.value = null
  }
}

// 群语音通话每 15 秒上报已产生的时长（与单聊一致，便于断线时仍能结算）。
let quotaReported = 0
function reportUsageTick() {
  if (!active.value) return
  const delta = elapsed.value - quotaReported
  if (delta <= 0) return
  quotaReported = elapsed.value
  // 经 WS 上报已用秒数（去重表），HTTP 累加配额。
  post({ type: 'call.usage', callId: callId.value, seconds: delta })
  void http.post('/call/usage', { seconds: delta, mediaType: 'audio' }).catch(() => undefined)
}

function checkQuota() {
  if (quotaRemaining.value === null) return
  const left = quotaRemaining.value - elapsed.value
  if (left <= 0) {
    emit('error', t('call.quotaExhausted'))
    leave()
    return
  }
  if (left <= 600 && elapsed.value % 15 === 0) {
    emit('error', t('call.voiceWarn10'))
    return
  }
  if (left <= 1800 && !quotaWarned30) {
    quotaWarned30 = true
    emit('error', t('call.voiceWarn30'))
  }
}

function toggleMic() {
  micOn.value = !micOn.value
  localStream.value?.getAudioTracks().forEach((track) => { track.enabled = micOn.value })
}

/** 处理服务端下发的 call.group.* 帧（由 ChatLayout 旁路喂入）。 */
async function handleFrame(frame: ServerFrame) {
  if (!frame.type.startsWith('call.group.')) return
  switch (frame.type) {
    case 'call.group.invite': {
      // 被邀请人：弹窗提示「来自：{群聊}的{邀请人}邀请你进行群聊语音通话」。
      groupCallStore.setInvite({
        callId: frame.callId,
        convId: frame.convId,
        convName: frame.convName,
        inviterId: frame.inviterId,
        inviterName: frame.inviterName,
      })
      break
    }
    case 'call.group.state': {
      if (frame.callId !== callId.value) return
      members.value = frame.members
      // 本端还没入列（服务端快照因竞态早于 join 返回）：忽略，等下一次
      if (!frame.members.some((m) => m.userId === props.selfId)) return
      // 成员减少：关掉对消失成员的连接
      for (const uid of Array.from(peers.keys())) {
        if (!frame.members.some((m) => m.userId === uid)) {
          const pc = peers.get(uid)
          if (pc) { try { pc.close() } catch { /* ignore */ } }
          peers.delete(uid)
          pendingIce.delete(uid)
          offered.delete(uid)
        }
      }
      // 建连：约定「userId 较小的一方发起 offer」，另一方等 offer 后回 answer。
      // 这样双方同时加入时也不会同时发 offer 造成协商冲突。
      for (const m of frame.members) {
        if (m.userId === props.selfId) continue
        if (isOfferer(m.userId)) await offerToMember(m.userId)
      }
      break
    }
    case 'call.group.peer': {
      if (frame.callId !== callId.value || frame.fromUserId === props.selfId) return
      const from = frame.fromUserId
      const pc = peers.get(from) ?? createPeer(from)
      if (!pc) return
      if (frame.peerType === 'offer') {
        const sdp = parseSdp(frame.sdp)
        if (!sdp) return
        // 收到 offer 的成员在回复前也要先有本地音轨
        if (localStream.value) {
          for (const track of localStream.value.getTracks()) {
            if (!pc.getSenders().some((s) => s.track === track)) pc.addTrack(track, localStream.value)
          }
        }
        await pc.setRemoteDescription(sdp as unknown as RTCSessionDescriptionInit)
        flushPendingIce(from, pc)
        const answer = await pc.createAnswer()
        await pc.setLocalDescription(answer)
        post({ type: 'call.group.answer', callId: callId.value, toUserId: from, sdp: JSON.stringify(answer) })
      } else if (frame.peerType === 'answer') {
        const sdp = parseSdp(frame.sdp)
        if (!sdp) return
        await pc.setRemoteDescription(sdp as unknown as RTCSessionDescriptionInit)
        flushPendingIce(from, pc)
      } else if (frame.peerType === 'cand') {
        const cand = parseSdp(frame.candidate)
        if (!cand || !isCandidatePlainObject(cand)) return
        if (pc.remoteDescription) {
          try { await pc.addIceCandidate(cand as RTCIceCandidateInit) } catch { /* 过期 candidate */ }
        } else {
          const list = pendingIce.get(from) ?? []
          list.push(cand as RTCIceCandidateInit)
          pendingIce.set(from, list)
        }
      }
      break
    }
    case 'call.group.relay': {
      // 有人无法 P2P：全员切服务器中继，重建所有连接
      if (frame.callId !== callId.value) return
      if (relayOnly.value) return
      relayOnly.value = true
      applyForceRelayToAll()
      break
    }
    case 'call.group.ended': {
      if (frame.callId !== callId.value) return
      cleanup()
      active.value = false
      callId.value = ''
      convId.value = 0
      members.value = []
      break
    }
  }
}

function parseSdp(raw: string | undefined): Record<string, unknown> | null {
  if (!raw) return null
  try {
    return JSON.parse(raw)
  } catch {
    return null
  }
}

/** candidate 的 JSON 形态检查（避免把不合规值灌进 addIceCandidate）。 */
function isCandidatePlainObject(v: unknown): boolean {
  return typeof v === 'object' && v !== null
}

function flushPendingIce(userId: number, pc: RTCPeerConnection) {
  const list = pendingIce.get(userId)
  if (!list) return
  pendingIce.delete(userId)
  for (const c of list) {
    pc.addIceCandidate(c).catch(() => undefined)
  }
}

function onWsDisconnect() {
  if (active.value) {
    cleanup()
    active.value = false
    callId.value = ''
  }
}

onBeforeUnmount(() => { cleanup() })

defineExpose({ handleFrame, startGroupCall, leave, onWsDisconnect })
</script>

<template>
  <Teleport :to="groupWindow.target.value">
    <!-- 群通话悬浮窗：可拖动（顶部拖动条），四角可调大小 -->
    <div
      v-if="active"
      class="call-float mc-elev-3"
      role="dialog"
      aria-modal="false"
      :aria-label="t('call.groupTitle')"
      :style="groupFloating.style()"
    >
      <div class="call-float__drag" :title="t('call.dragWindow')" @pointerdown="groupFloating.startDrag">
        <span class="call-float__drag-grip" aria-hidden="true" />
      </div>
      <span class="call-float__resize call-float__resize--nw" @pointerdown="groupFloating.startResize('nw', $event)" />
      <span class="call-float__resize call-float__resize--ne" @pointerdown="groupFloating.startResize('ne', $event)" />
      <span class="call-float__resize call-float__resize--sw" @pointerdown="groupFloating.startResize('sw', $event)" />
      <span class="call-float__resize call-float__resize--se" @pointerdown="groupFloating.startResize('se', $event)" />
      <div class="call-float__voice">
        <div class="call-float__members">
          <div v-for="m in members" :key="m.userId" class="call-float__member">
            <AvatarBadge
              :name="m.nickname || t('message.userFallback', { n: m.userId })"
              :src="m.avatar"
              :color="'var(--td-brand-color)'"
              :size="48"
            />
            <span class="call-float__member-name">{{ m.nickname || t('message.userFallback', { n: m.userId }) }}</span>
          </div>
        </div>
        <!-- 每个远端成员一个隐藏 audio -->
        <template v-for="m in otherMembers" :key="'audio-' + m.userId">
          <audio :ref="(el) => (audioEls[m.userId] = el as HTMLAudioElement | null)" autoplay />
        </template>
      </div>
      <div class="call-float__bar">
        <span class="call-float__status">{{ statusText }}</span>
        <span v-if="groupRouteText" class="call-float__route" :title="t('call.routeTitle')">{{ groupRouteText }}</span>
        <span v-if="relayHint" class="call-float__countdown" :title="relayHint">⚠</span>
        <UiButton variant="text" shape="circle" size="small" :aria-label="micOn ? t('call.micOff') : t('call.micOn')" @click="toggleMic">
          <template #icon><MicrophoneIcon v-if="micOn" size="18px" /><SoundMuteIcon v-else size="18px" /></template>
        </UiButton>
        <UiButton variant="text" shape="circle" size="small" :aria-label="t('call.groupInviteButton')" :title="t('call.groupInviteButton')" @click="inviteVisible = true">
          <template #icon><UsergroupIcon size="18px" /></template>
        </UiButton>
        <UiButton theme="danger" variant="text" shape="circle" size="small" :aria-label="t('call.groupLeave')" :title="t('call.groupLeave')" @click="leave">
          <template #icon><CallOffIcon size="18px" /></template>
        </UiButton>
      </div>
      <span
        v-if="showQuotaCountdown"
        class="call-float__countdown call-float__quota"
        :class="{ 'is-near': quotaNear }"
        :title="t('call.quotaRemaining')"
      >
        {{ t('call.quotaRemaining') }} {{ quotaText }}
      </span>
    </div>

    <!-- 邀请群成员加入群通话 -->
    <UiDialog v-if="inviteVisible" v-model:visible="inviteVisible" :header="t('call.groupInviteTitle')">
      <div class="call-invite">
        <p v-if="!inviteCandidates.length" class="call-invite__empty">{{ t('call.groupInviteEmpty') }}</p>
        <button
          v-for="m in inviteCandidates"
          :key="m.id"
          type="button"
          class="call-invite__row"
          @click="inviteMember(m.id, m.name)"
        >
          <span class="call-invite__name">{{ m.name }}</span>
          <span class="call-invite__action">{{ t('call.groupInviteButton') }}</span>
        </button>
      </div>
    </UiDialog>
  </Teleport>
</template>

<style scoped>
.call-float {
  position: fixed;
  z-index: 900;
  display: flex;
  flex-direction: column;
  padding: 0 14px 12px;
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  min-width: 340px;
  min-height: 150px;
  overflow: hidden;
}

/* 顶部拖动条 */
.call-float__drag {
  height: 18px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: move;
  touch-action: none;
  margin: 0 -14px 4px;
}
.call-float__drag-grip {
  width: 36px;
  height: 4px;
  border-radius: 2px;
  background: var(--td-component-border);
}
/* 四角调整大小手柄 */
.call-float__resize {
  position: absolute;
  width: 14px;
  height: 14px;
  z-index: 2;
}
.call-float__resize--nw { left: 0; top: 0; cursor: nwse-resize; }
.call-float__resize--ne { right: 0; top: 0; cursor: nesw-resize; }
.call-float__resize--sw { left: 0; bottom: 0; cursor: nesw-resize; }
.call-float__resize--se { right: 0; bottom: 0; cursor: nwse-resize; }

.call-float__voice {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  gap: 10px;
}

.call-float__members {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  max-width: 320px;
}

.call-float__member {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  width: 64px;
}

.call-float__member-name {
  font-size: 12px;
  color: var(--td-text-color-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 64px;
}

.call-float__bar {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
}

.call-float__status {
  flex: 1;
  font-size: 13px;
  color: var(--td-text-color-primary);
}

.call-float__countdown {
  font-size: 13px;
  color: var(--td-warning-color);
}

.call-float__quota {
  margin-top: 6px;
  color: var(--td-text-color-secondary);
}

.call-float__quota.is-near {
  color: var(--td-warning-color);
}

.call-invite {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 320px;
  overflow: auto;
  min-width: 240px;
}

.call-invite__empty {
  margin: 0;
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

.call-invite__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  width: 100%;
  padding: 8px 10px;
  border: none;
  border-radius: var(--mc-radius-md, 8px);
  background: transparent;
  color: var(--td-text-color-primary);
  font-size: 14px;
  cursor: pointer;
}

.call-invite__row:hover {
  background: var(--td-bg-color-container-hover, rgba(255, 255, 255, 0.06));
}

.call-invite__action {
  font-size: 12px;
  color: var(--td-brand-color);
}

/* 连接路线标签（内网直连 / P2P / 服务器中转） */
.call-float__route {
  padding: 1px 8px;
  border-radius: var(--mc-radius-pill);
  font-size: 11px;
  line-height: 18px;
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
  white-space: nowrap;
}
</style>

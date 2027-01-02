<script setup lang="ts">
/**
 * 一对一视频通话（WebRTC 信令 UI）。
 * 媒体端到端（RTCPeerConnection），服务端只中继 call.* 帧（后端需求规格 §3.3.1）。
 * 本组件自包含 Teleport，父组件只需把 ServerFrame 喂给 handleFrame()、
 * 把 startCall() 接到会话侧入口，并通过 send 事件上行。
 */
import { uuid } from '@/core/network/uuid'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  CallIcon, CallOffIcon, MicrophoneIcon, SoundMuteIcon, CameraIcon, CameraOffIcon, DesktopIcon,
} from '@/components/ui/icons'
import UiButton from '@/components/ui/UiButton.vue'
import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { http } from '@/core/network/http'
import { useAppI18n } from '@/composables/useAppI18n'
import { useFloatingWindow, type FloatingRect, type FloatingMinSize } from '@/composables/useFloatingWindow'
import { useCallWindowTarget } from '@/composables/useCallWindowTarget'
import { usePrefsStore } from '@/stores/prefs'
import { useAuthStore } from '@/stores/auth'
import type { ClientFrame, ServerFrame } from '@/types/proto'
import {
  classifyMediaError, classifyRoute, classifyTransport, endedPresentation, formatDuration, normalizeMediaType,
  normalizeRelayReason, relayBlockReasonKey, relayReasonKey, resolveRelayFailure, routeLabelKey,
  safeParseJson, shouldHandleFrame,
  type CallRoute, type CallState, type IceServer, type MediaType, type RelayDiag, type RelayFailReason,
} from './logic'
import { applyLowLatencyReceiver, connectSfu, sfuRoomUrl, type SfuSession } from './sfu'
import {
  AutoQualityController, DEFAULT_AUTO_TIER, VIDEO_TIER_SPECS, normalizeVideoQuality, qualityOptionsFor,
  readStoredVideoQuality, sampleQuality, tierForChoice, videoConstraintsFor, videoTierLabel,
  writeStoredVideoQuality, type VideoQualityChoice, type VideoTier,
} from './quality'

const props = defineProps<{
  /** 上行出口：返回 false 表示 WS 未连接 */
  send: (frame: ClientFrame) => boolean
  /** 当前登录用户 id（用于判断来电是否自己发起） */
  selfId: number
}>()
const emit = defineEmits<{ error: [message: string] }>()
const { t } = useAppI18n()
const prefs = usePrefsStore()

const state = ref<CallState>('idle')
const callId = ref('')
const peerId = ref(0)
const peerName = ref('')
const peerAvatar = ref('')
const mediaType = ref<MediaType>('video')
const isCaller = ref(false)
// 对端设备 sid 由服务端从 callId 推导，前端不再需要保存/发送 toSid（修复被叫无法回 answer）
const localStream = ref<MediaStream | null>(null)
const localVideo = ref<HTMLVideoElement | null>(null)
const remoteVideo = ref<HTMLVideoElement | null>(null)
// 语音通话用隐藏 audio 元素播放远端声音（video 元素在语音模式下不渲染）
const remoteAudio = ref<HTMLAudioElement | null>(null)
const micOn = ref(true)
const camOn = ref(true)
const elapsed = ref(0)
const iceServers = ref<IceServer[]>([])
const forceRelay = ref(false)
// sfuUrl 非空且为视频通话时走 SFU 转发（SDP 由 SFU 统一协商，不再点对点交换）。
const sfuUrl = ref('')
// 站点开启了「强制全部走中继」：语音通话也统一走 SFU 服务器中转（不依赖 TURN；视频本来就
// 走 SFU）。`forceRelay`（TURN 可用）与 `forceRelayUnavailable`（TURN 不可用）都算开启——
// 这是同一个站点开关，两端判断一致，不会出现一端 P2P 一端 SFU 的错配。
const forceRelaySiteOn = ref(false)
// 本次通话是否已拿到可用 ICE 配置（每通电话重新拉取，避免复用过期 TURN 凭据）。
const iceConfigLoaded = ref(false)
// 中转重试进度文字：只显示在浮窗状态栏，不弹 toast（少打扰，只在最终失败时弹提示卡片）。
const relayRetryText = ref('')
let relayRetryClearTimer: ReturnType<typeof setTimeout> | null = null
// 服务端为本次通话签发的短期房间令牌（按 callId 隔离媒体）；收到 call.sfu 帧后填充。
const sfuToken = ref('')
let sfuSession: SfuSession | null = null
// 是否已发起 SFU 连接（call.sfu 与 call.accepted 可能先后到达，只连一次）。
let sfuStarted = false
// 握手中会话的取消句柄：cleanup() 时 abort，确保 pending 的 WebSocket/PC 也会被关闭。
let sfuAbort: AbortController | null = null
// 当前连接路线（内网直连 / P2P / 服务器中转）：由 pc.getStats() 的 selected candidate pair 推导
const route = ref<CallRoute | null>(null)

// ===== 浮窗几何：可拖动 + 四角可调大小（最小：语音 340x150，视频 350x280）=====
const CALL_RECT_KEY = 'mc_call_rect'
function readCallRect(): FloatingRect | null {
  try {
    const raw = JSON.parse(localStorage.getItem(CALL_RECT_KEY) ?? 'null') as Partial<FloatingRect> | null
    if (!raw || typeof raw.x !== 'number' || typeof raw.y !== 'number' || typeof raw.w !== 'number' || typeof raw.h !== 'number') return null
    return { x: raw.x, y: raw.y, w: raw.w, h: raw.h }
  } catch {
    return null
  }
}
const floatingMin = computed<FloatingMinSize>(() =>
  mediaType.value === 'video' ? { w: 350, h: 280 } : { w: 340, h: 150 },
)
const floating = useFloatingWindow(floatingMin, ref(readCallRect()), (r) => {
  try { localStorage.setItem(CALL_RECT_KEY, JSON.stringify(r)) } catch { /* ignore */ }
})
// 每次通话开始（进入 connecting/active 且是该次通话）时按当前媒体类型重新初始化几何
let floatingInitFor = ''
watch([state, mediaType], ([st, mt]) => {
  if (st !== 'connecting' && st !== 'active') return
  const key = `${callId.value}|${mt}`
  if (floatingInitFor === key) return
  floatingInitFor = key
  floating.init()
})

// ===== 通话窗口：页面上（body）或独立窗口（Document PiP，按用户偏好）=====
const callActive = computed(() => state.value === 'connecting' || state.value === 'active')
const callWindow = useCallWindowTarget(computed(() => prefs.callWindowMode), { width: 380, height: 480 }, callActive)

let routeTimer: ReturnType<typeof setInterval> | null = null
// SFU 模式的连接信息上报定时器（与 P2P 的 routeTimer 互补，同一时刻只有一个在跑）
let transportTimer: ReturnType<typeof setInterval> | null = null
const quotaRemaining = ref<number | null>(null)
const quotaWarned30 = ref(false)
const quotaWarned10 = ref(false)
const quotaExhausted = ref(false)
// 本次通话已向服务端上报的秒数：每 15 秒上报一次，避免断线漏记。
let quotaReported = 0
let quotaReportTimer: ReturnType<typeof setInterval> | null = null
let pc: RTCPeerConnection | null = null
// P2P 模式下把远端所有轨道收进同一个 MediaStream（与 SFU 会话同思路：SDP 不带 msid 时
// 音轨 / 视频轨会各自成流，逐轨覆盖 srcObject 会导致有画无声或第一轨丢失）
let p2pRemoteStream: MediaStream | null = null
let elapsedTimer: ReturnType<typeof setInterval> | null = null
let incomingTimer: ReturnType<typeof setTimeout> | null = null
let connectingTimer: ReturnType<typeof setTimeout> | null = null
// 连接暂态中断的宽限计时器：disconnected 可能是 ICE 换路径 / 网络抖动
let disconnectTimer: ReturnType<typeof setTimeout> | null = null
// 防重入守卫：state 检查在 await 之前，快速双击会在 await 期间二次进入
let starting = false
let accepting = false
const pendingIce: RTCIceCandidateInit[] = []

// 媒体现在在 state 进入 connecting 之前就已采集（必须在用户手势内），
// 此时浮窗里的 <video> 还没挂载；元素挂载后再补绑本地预览，否则画面是黑的。
watch(localVideo, (el) => {
  if (el && localStream.value) {
    el.srcObject = localStream.value
    resumePlay(el)
    // 浮窗是条件渲染 + Teleport 出来的：挂载当下元素可能还没真正进入文档，play() 会被拒绝，
    // 元素随后停在第一帧（小窗里就是一张不动的头像），而采集/发送不受影响（对方画面实时）。
    // 等本次渲染结束（nextTick）后再兜底启动一次本地预览。
    void nextTick(ensureLocalPreviewPlaying)
  }
})

/**
 * 远端媒体流（音视频轨合并后的单一 MediaStream）。
 * 挂在 ref 上以便 <video> 元素重建（切换媒体类型、转入/转出独立小窗）后重新绑定，
 * 否则新挂载的元素 srcObject 为空，对端画面就是全黑。
 */
const remoteStream = ref<MediaStream | null>(null)

/** 主动播放：部分浏览器（iOS Safari / 自动播放策略）对 srcObject 赋值后不会自动起播。 */
function resumePlay(el: HTMLMediaElement | null): void {
  if (!el) return
  try {
    const p = el.play?.()
    if (p && typeof p.catch === 'function') p.catch(() => { /* 需用户手势时忽略，点击画面可重试 */ })
  } catch {
    /* 旧浏览器 play 不返回 Promise */
  }
}

/**
 * 本地预览「播放自愈」：确保小窗里的本地 <video> 真正在播放，而不是只渲染了第一帧。
 *
 * 浮窗里的本地预览是条件渲染 + Teleport 出来的，刚挂载那一刻元素可能还没进入文档，
 * 此时 play() 会被浏览器拒绝（Promise reject 被吞掉），元素就停在第一帧——看起来像
 * 「自己的画面是一张不动的头像」，而摄像头采集与 SFU 发送都正常，对方看到的仍是实时画面。
 * 因此由挂载后的 nextTick、接通（enterActive）、每秒计时器以及页面恢复可见时反复调用：
 * 只要发现它处于暂停状态就重新 play()，成功后 paused 为 false，后续调用只是空检查。
 */
function ensureLocalPreviewPlaying(): void {
  const el = localVideo.value
  const stream = localStream.value
  if (!el || !stream) return
  // 本地预览必须静音（避免回声，也是浏览器允许自动播放的前提）
  if (!el.muted) el.muted = true
  el.playsInline = true
  // 屏幕共享期间预览绑的是屏幕流，不能被本地摄像头流覆盖
  if (el.srcObject !== stream && !screenSharing.value) el.srcObject = stream
  if (el.paused) resumePlay(el)
}

/**
 * 摄像头轨标记为 'motion'（contentHint）：弱网 / 限码率时让编码器优先保帧率与运动流畅度，
 * 而不是把码率花在静态细节上——对方看到的画面更跟手、不卡顿。屏幕共享轨不标记（应优先清晰度）。
 */
function markMotionHint(track: MediaStreamTrack | undefined | null): void {
  if (!track) return
  try {
    track.contentHint = 'motion'
  } catch {
    /* 旧浏览器不支持 contentHint：忽略 */
  }
}

/** 把远端流绑到 <video>/<audio> 并尝试起播（幂等，可重复调用）。 */
function attachRemoteStream(el: HTMLMediaElement | null, stream: MediaStream | null): void {
  if (!el || !stream) return
  if (el.srcObject !== stream) el.srcObject = stream
  resumePlay(el)
}

watch(remoteVideo, (el) => {
  if (el && remoteStream.value) attachRemoteStream(el, remoteStream.value)
})
watch(remoteAudio, (el) => {
  if (el && remoteStream.value) attachRemoteStream(el, remoteStream.value)
})

/** 点击远端画面：自动播放被浏览器拦截时，用这次手势恢复播放。 */
function onRemoteVideoClick(): void {
  resumePlay(remoteVideo.value)
}

/** 点击本地小窗：浏览器策略拦截自动播放时，用这次手势恢复本地预览播放。 */
function onLocalVideoClick(): void {
  ensureLocalPreviewPlaying()
  resumePlay(localVideo.value)
}

const statusText = computed(() => {
  if (state.value === 'incoming') {
    return mediaType.value === 'video' ? t('call.incomingVideo') : t('call.incomingAudio')
  }
  // 中转重试进度直接显示在状态栏（不是弹窗），最终仍失败才由提示卡片告知责任与原因
  if (relayRetryText.value && (state.value === 'connecting' || state.value === 'active')) {
    return relayRetryText.value
  }
  if (state.value === 'connecting') return t('call.connecting')
  if (state.value === 'active') return `${t('call.connected')} | ${formatDuration(elapsed.value)}`
  return ''
})

const quotaLeftSeconds = computed(() => {
  if (quotaRemaining.value === null) return null
  const left = quotaRemaining.value - elapsed.value
  return left > 0 ? left : 0
})

// 浮窗常驻显示剩余时长：限时用户始终显示「剩余 mm:ss」；剩余 ≤ 10 分钟时用告警色高亮。
const quotaCountdown = computed(() => {
  if (state.value !== 'active') return ''
  const left = quotaLeftSeconds.value
  if (left === null) return ''
  return formatQuotaLeft(left)
})

const quotaCountdownNear = computed(() => {
  const left = quotaLeftSeconds.value
  return left !== null && left <= 600
})

/** 返回是否发送成功；关键帧发送失败由调用方回滚状态（避免前后端状态分叉）。 */
function post(frame: ClientFrame): boolean {
  const ok = props.send(frame)
  if (!ok) emit('error', t('chat.reconnecting'))
  return ok
}

// measureStunLatency 测量单个 STUN 地址的 ICE 收集耗时（毫秒）。
// toUrls 统一处理单个/多个 ICE 地址。
function toUrls(urls: string | string[] | undefined): string[] {
  if (!urls) return []
  return Array.isArray(urls) ? urls : [urls]
}

function measureStunLatency(url: string, timeoutMs = 3000): Promise<number> {
  return new Promise((resolve) => {
    let done = false
    const finish = (ms: number) => {
      if (done) return
      done = true
      clearTimeout(timer)
      try {
        pc.close()
      } catch {
        // 忽略关闭异常
      }
      resolve(ms)
    }
    const pc = new RTCPeerConnection({ iceServers: [{ urls: url }] })
    const timer = setTimeout(() => finish(timeoutMs), timeoutMs)
    const started = Date.now()
    pc.addEventListener("icegatheringstatechange", () => {
      if (pc.iceGatheringState === "complete") finish(Date.now() - started)
    })
    pc.addEventListener("icecandidate", (e) => {
      if (!e.candidate) finish(Date.now() - started)
    })
    try {
      pc.createDataChannel("probe")
      pc.createOffer().then((offer) => pc.setLocalDescription(offer)).catch(() => finish(timeoutMs))
    } catch {
      finish(timeoutMs)
    }
  })
}

// pickFastestStun 在多个 STUN 地址中选出响应最快的一个；只有一个时不测速。
async function pickFastestStun(urls: string[]): Promise<string[]> {
  if (urls.length <= 1) return urls
  const results = await Promise.all(
    urls.map(async (url) => ({ url, ms: await measureStunLatency(url) })),
  )
  results.sort((a, b) => a.ms - b.ms)
  const best = results[0]
  if (!best) return urls
  return [best.url]
}

/**
 * 加载 ICE / TURN 配置。
 * 返回 false 表示「本次通话不能继续」：站长开启了强制中继但拿不到 TURN 凭据时，
 * 不再悄悄回退直连/P2P —— 直接提示具体的无法中转原因并结束本次通话（调用方负责收尾）。
 */
interface CallConfigPayload {
  iceServers?: IceServer[]
  forceRelay?: boolean
  forceRelayUnavailable?: boolean
  forceRelayReason?: string
  sfuUrl?: string
}

/** 拉取通话配置的最大尝试次数与退避基数：网络/网关瞬时抖动时静默重试，不弹任何提示。 */
const CONFIG_MAX_ATTEMPTS = 4
const CONFIG_RETRY_BASE_MS = 300
/** 配置重试的总时间预算：网关慢时（每次最多 4s）不能把发起通话拖太久。 */
const CONFIG_RETRY_BUDGET_MS = 5000

function configSleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

/** 强制中继拿不到 TURN（且重试后仍失败）时，按之前约定的最终提示卡片告知原因并挂断。 */
function showRelayBlockedNotice(reasonCode: string): void {
  const reason = t(relayBlockReasonKey(reasonCode) as 'call.relayBlockReason_unknown')
  relayFailNotice.value = {
    before: t('call.relayFailSelfBefore', { reason }),
    linkText: t('call.natTestLink'),
    linkUrl: t('call.natTestLink'),
    after: t('call.relayFailSelfAfter'),
  }
}

/**
 * 加载 ICE / TURN / SFU 配置。
 *
 * 策略（兼顾成功率与「少弹提示」）：
 *   1. 接口请求失败或服务端回报「强制中继拿不到 TURN」时，静默重试若干次（网络抖动、
 *      语音网关瞬时故障都能自愈），重试期间不弹任何提示；
 *   2. 重试后仍拿不到 TURN 且配置了 SFU：**改走 SFU 服务器中转**（视频本来就走 SFU；
 *      语音此时也切到 SFU，仍是服务器中转而非 P2P），正常接通、不弹提示；
 *   3. 连 SFU 都没有（纯语音且无 TURN），或配置接口彻底不可达（无法确认强制中继策略，
 *      不能放行 P2P）：才按具体原因弹出最终提示卡片并返回 false 中止本次通话。
 */
async function loadIceConfig(): Promise<boolean> {
  if (iceConfigLoaded.value) return true
  const started = Date.now()
  let lastKind: 'net' | 'relay' | '' = ''
  let relayReason = ''
  let lastStun: IceServer[] = []
  for (let attempt = 1; attempt <= CONFIG_MAX_ATTEMPTS; attempt += 1) {
    let data: CallConfigPayload
    try {
      // 必须走统一 REST 客户端（带 Bearer）：/api/call/config 在鉴权组，
      // 裸 fetch 不带 Authorization 会恒 401，STUN/TURN 从未下发（跨 NAT 打不通）
      data = await http.get<CallConfigPayload>('/call/config')
    } catch {
      lastKind = 'net'
      if (attempt < CONFIG_MAX_ATTEMPTS && Date.now() - started < CONFIG_RETRY_BUDGET_MS) {
        await configSleep(CONFIG_RETRY_BASE_MS * attempt)
        continue
      }
      break
    }
    lastStun = data.iceServers ?? []
    sfuUrl.value = typeof data.sfuUrl === 'string' ? data.sfuUrl.trim() : ''
    if (data.forceRelayUnavailable) {
      lastKind = 'relay'
      relayReason = typeof data.forceRelayReason === 'string' ? data.forceRelayReason : ''
      // 语音网关可能只是瞬时故障：静默重试，成功前不提示用户
      if (attempt < CONFIG_MAX_ATTEMPTS && Date.now() - started < CONFIG_RETRY_BUDGET_MS) {
        await configSleep(CONFIG_RETRY_BASE_MS * attempt)
        continue
      }
      break
    }
    // 正常拿到配置
    iceServers.value = lastStun
    // 多台 STUN 时先测速，只保留最快的一台；仅一台则跳过测速。
    const stunUrls = lastStun.flatMap((s) => toUrls(s.urls)).filter((u) => u.startsWith('stun:'))
    const fastest = await pickFastestStun(stunUrls)
    if (fastest.length) {
      iceServers.value = iceServers.value.map((s) => {
        const urls = toUrls(s.urls).filter((u) => !u.startsWith('stun:'))
        return { ...s, urls: [...urls, ...fastest] }
      })
    }
    forceRelay.value = data.forceRelay === true
    forceRelaySiteOn.value = data.forceRelay === true
    iceConfigLoaded.value = true
    return true
  }

  // 重试耗尽仍没拿到可用配置
  iceServers.value = []
  forceRelay.value = false
  forceRelaySiteOn.value = false
  if (lastKind === 'relay') {
    if (sfuUrl.value !== '') {
      // 用 SFU 做服务器中转（保留 STUN 作为 SFU 的反射候选来源）：仍是服务器中转，不回退 P2P
      iceServers.value = lastStun
      forceRelaySiteOn.value = true
      iceConfigLoaded.value = true
      return true
    }
    showRelayBlockedNotice(relayReason || 'turn_not_configured')
    return false
  }
  // 配置接口不可达：强制中继策略未知，fail-closed（不再静默回退直连 P2P）
  showRelayBlockedNotice('config_unreachable')
  return false
}

function createPC(): boolean {
  if (pc) return true
  if (typeof RTCPeerConnection === 'undefined') {
    emit('error', t('call.unsupported'))
    return false
  }
  pc = new RTCPeerConnection({ iceServers: iceServers.value, ...(forceRelay.value ? { iceTransportPolicy: 'relay' as RTCIceTransportPolicy } : {}) })
  // 媒体可能在 PC 之前就已采集（必须在用户手势内先 getUserMedia，见 startCall/accept），
  // 这里补挂已有音轨，避免「先建 PC 再采集」的顺序依赖。
  if (localStream.value) {
    for (const track of localStream.value.getTracks()) {
      if (!pc.getSenders().some((s) => s.track === track)) pc.addTrack(track, localStream.value)
    }
  }
  pc.onicecandidate = (e) => {
    if (e.candidate && state.value !== 'idle') {
      post({ type: 'call.ice', callId: callId.value, candidate: JSON.stringify(e.candidate) })
    }
  }
  pc.ontrack = (e) => {
    // 与 SFU 会话保持一致：远端音轨 / 视频轨可能各自触发一次 ontrack（SDP 未带 msid 时
    // 浏览器会为每条轨生成独立 MediaStream），必须把轨累积进同一个 MediaStream 并复用同一对象，
    // 否则后到的那条轨会把先到的轨从 srcObject 上覆盖掉（视频通话有声无画 / 有画无声）。
    const track = e.track
    if (track) applyLowLatencyReceiver(e.receiver)
    if (!p2pRemoteStream) p2pRemoteStream = new MediaStream()
    if (track && !p2pRemoteStream.getTracks().some((t) => t.id === track.id)) {
      p2pRemoteStream.addTrack(track)
      track.addEventListener('ended', () => {
        try { p2pRemoteStream?.removeTrack(track) } catch { /* 已经移除 */ }
      })
    }
    const stream = p2pRemoteStream
    remoteStream.value = stream
    if (mediaType.value === 'audio') {
      // 语音通话：远端媒体绑到隐藏 audio（视频轨不渲染，仅播放声音）
      attachRemoteStream(remoteAudio.value, stream)
    } else {
      // 视频通话：统一挂到浮窗里的 <video>（其自带音轨，不重复绑 remoteAudio）
      attachRemoteStream(remoteVideo.value, stream)
    }
  }
  pc.onconnectionstatechange = () => {
    const st = pc?.connectionState
    // failed 是终态；closed 由本端 pc.close() 触发（cleanup 中），不在此处理；
    // disconnected 常是暂时性的（ICE 换路径、Wi-Fi 抖动），给 10s 宽限，
    // 期间恢复 connected 即撤销，超时才挂断。
    if (st === 'failed') {
      finish('error')
      return
    }
    if (st === 'disconnected') {
      if (!disconnectTimer) {
        disconnectTimer = setTimeout(() => {
          disconnectTimer = null
          if (pc?.connectionState === 'disconnected') finish('error')
        }, 10_000)
      }
      return
    }
    if (st === 'connected' && state.value === 'connecting') {
      enterActive()
    } else if (st === 'connected') {
      // 通话中从 disconnected 恢复 / 切换媒体后重连：撤销宽限，并按当前画质档位补设发送码率上限
      if (disconnectTimer) { clearTimeout(disconnectTimer); disconnectTimer = null }
      void applySenderQuality()
    }
  }
  return true
}

/** 连接已建立：切到 active、启动计时与配额检查（P2P 与 SFU 共用）。 */
function enterActive() {
  // 幂等：connected 可能在 disconnected 抖动后重复触发，只管从 connecting 迁入一次，
  // 否则会重置计时并叠加多个 setInterval；已 ended/idle 时迟到的 connected 也不能复活通话。
  if (state.value !== 'connecting') return
  if (disconnectTimer) { clearTimeout(disconnectTimer); disconnectTimer = null }
  if (connectingTimer) { clearTimeout(connectingTimer); connectingTimer = null }
  if (elapsedTimer) { clearInterval(elapsedTimer); elapsedTimer = null }
  // 本次尝试已接通：清掉单次尝试超时计时，并把中转重试计数归零（之后若掉线重新从第 1 次开始）
  if (sfuAttemptTimer) { clearTimeout(sfuAttemptTimer); sfuAttemptTimer = null }
  relayAttempt = 0
  retryingSfu = false
  state.value = 'active'
  elapsed.value = 0
  quotaReported = 0
  // 接通后再兜底启动一次本地预览播放（防止元素挂载时 play 被拒绝后一直停在第一帧）
  ensureLocalPreviewPlaying()
  elapsedTimer = setInterval(() => {
    elapsed.value += 1
    checkCallQuota()
    // 视频通话每秒自检：本地预览与远端画面被浏览器 / 系统暂停（切后台、自动播放策略等）时自动重新起播
    if (mediaType.value === 'video') {
      ensureLocalPreviewPlaying()
      if (remoteVideo.value?.paused) resumePlay(remoteVideo.value)
    }
  }, 1000)
  if (quotaReportTimer) clearInterval(quotaReportTimer)
  quotaReportTimer = setInterval(reportCallUsageTick, 15_000)
  void loadCallQuota()
  // 视频通话：按当前画质档位设置采集分辨率与发送码率，并启动自动画质监测
  startQualityMonitor()
  // SFU 走服务器转发，路线固定显示「服务器中转」；P2P 才需要从 stats 取候选对。
  if (isSfuMode()) {
    route.value = 'relay'
    // SFU 模式没有 P2P 候选对：定时按 wss(tcp/443) 上报中转信息，后台「通话管理」可见。
    stopTransportPolling()
    reportSfuTransport()
    transportTimer = setInterval(reportSfuTransport, 5000)
  } else {
    startRoutePolling()
  }
  // 初始化本地视频状态并通知对端（自动切换媒体类型依据）；随后评估一次自动切换。
  localVideoActive.value = screenSharing.value || (mediaType.value === 'video' && camOn.value)
  notifyVideoState()
  evaluateAutoSwitch()
}

/**
 * 是否走 SFU：
 *   - 视频通话且站长配置了 SFU 地址：始终走 SFU；
 *   - 语音通话：站点开启强制中继且配置了 SFU 时，也走 SFU 服务器中转（forceRelaySiteOn）。
 */
function isSfuMode(): boolean {
  if (sfuUrl.value === '') return false
  return mediaType.value === 'video' || (mediaType.value === 'audio' && forceRelaySiteOn.value)
}

/**
 * 在收到服务端签发的房间令牌后建立 SFU 会话（视频通话）。
 *
 * 与 P2P 的区别：SDP 由 SFU 主动下发 offer，本端只回答 answer；
 * 媒体轨按需挂到本地 <video>/<audio> 上，不再走 call.offer/answer 信令。
 */
// ===== 服务器中转（SFU）连接失败：自动重试最多 10 次，10 次都失败才给出最终责任提示 =====
const MAX_RELAY_RETRIES = 10
/** 单次尝试内等待媒体通道连上的超时（毫秒），超时视为本次失败并进入下一次重试。 */
const SFU_ATTEMPT_TIMEOUT = 10_000
let relayAttempt = 0
/** 正在等待下一次重试（防止失败回调重入叠加多次重连）。 */
let retryingSfu = false
let sfuAttemptTimer: ReturnType<typeof setTimeout> | null = null
let relayRetryTimer: ReturnType<typeof setTimeout> | null = null
let finalDiagTimer: ReturnType<typeof setTimeout> | null = null
let finalDiagPhase = false
let ownFinalDiag: RelayDiag | null = null
let peerFinalDiag: RelayDiag | null = null
/** 中转重试 10 次仍失败的最终提示（挂断后仍保留，由用户手动关闭）。 */
const relayFailNotice = ref<{
  before: string
  linkText?: string
  linkUrl?: string
  after?: string
} | null>(null)

function clearRelayTimers(): void {
  if (sfuAttemptTimer) { clearTimeout(sfuAttemptTimer); sfuAttemptTimer = null }
  if (relayRetryTimer) { clearTimeout(relayRetryTimer); relayRetryTimer = null }
  if (finalDiagTimer) { clearTimeout(finalDiagTimer); finalDiagTimer = null }
  if (relayRetryClearTimer) { clearTimeout(relayRetryClearTimer); relayRetryClearTimer = null }
}

/** 状态栏显示中转重试进度（5 秒后自动消失，不弹窗）。 */
function setRelayRetryText(text: string): void {
  relayRetryText.value = text
  if (relayRetryClearTimer) clearTimeout(relayRetryClearTimer)
  relayRetryClearTimer = setTimeout(() => {
    relayRetryClearTimer = null
    relayRetryText.value = ''
  }, 5000)
}

function clearRelayRetryText(): void {
  if (relayRetryClearTimer) { clearTimeout(relayRetryClearTimer); relayRetryClearTimer = null }
  relayRetryText.value = ''
}

/** 新的一通电话 / 切换媒体通道：清掉上一轮的诊断与重试状态（保留最终提示由用户手动关）。 */
function resetRelayRound(clearNotice = false): void {
  clearRelayTimers()
  clearRelayRetryText()
  relayAttempt = 0
  retryingSfu = false
  finalDiagPhase = false
  ownFinalDiag = null
  peerFinalDiag = null
  if (clearNotice) relayFailNotice.value = null
}

function postCallDiag(frame: {
  phase: 'retry' | 'final'
  attempt: number
  reason: string
  hasRelay?: boolean
  relayMs?: number
  score?: number
}): void {
  if (!callId.value) return
  const out: Extract<ClientFrame, { type: 'call.diag' }> = {
    type: 'call.diag',
    callId: callId.value,
    phase: frame.phase,
    attempt: frame.attempt,
    reason: frame.reason,
  }
  if (frame.hasRelay !== undefined) out.hasRelay = frame.hasRelay
  if (frame.relayMs !== undefined) out.relayMs = frame.relayMs
  if (frame.score !== undefined) out.score = frame.score
  post(out)
}

/** 关掉当前这次 SFU 媒体会话（保留通话状态与计时），重试前复位。 */
function closeSfuSession(): void {
  stopRoutePolling()
  stopTransportPolling()
  if (sfuAbort) { sfuAbort.abort(); sfuAbort = null }
  sfuSession?.close()
  sfuSession = null
  sfuStarted = false
  if (sfuAttemptTimer) { clearTimeout(sfuAttemptTimer); sfuAttemptTimer = null }
}

/** 探测本机能否从 TURN 拿到中继候选：拿不到说明本端到中转/语音服务器不通（用于责任判定）。 */
function probeRelaySupport(): Promise<{ hasRelay: boolean; relayMs: number }> {
  const hasTurn = iceServers.value.some((s) => toUrls(s.urls).some((u) => u.startsWith('turn:')))
  if (!hasTurn || typeof RTCPeerConnection === 'undefined') return Promise.resolve({ hasRelay: false, relayMs: 0 })
  return new Promise((resolve) => {
    let done = false
    const started = Date.now()
    const probe = new RTCPeerConnection({ iceServers: iceServers.value, iceTransportPolicy: 'relay' })
    const finish = (ok: boolean) => {
      if (done) return
      done = true
      clearTimeout(timer)
      try { probe.close() } catch { /* 忽略关闭异常 */ }
      resolve({ hasRelay: ok, relayMs: ok ? Math.round(Date.now() - started) : 8000 })
    }
    const timer = setTimeout(() => finish(false), 2500)
    probe.onicecandidate = (e) => {
      if ((e.candidate?.candidate ?? '').includes(' typ relay')) finish(true)
    }
    try {
      probe.createDataChannel('mc-relay-probe')
      void probe.createOffer().then((o) => probe.setLocalDescription(o)).catch(() => finish(false))
    } catch {
      finish(false)
    }
  })
}

function showRelayFailureNotice(verdict: { culprit: 'self' | 'peer'; reason: string }): void {
  const reason = t(relayReasonKey(verdict.reason) as 'call.relayReasonUnknown')
  if (verdict.culprit === 'peer') {
    relayFailNotice.value = {
      before: t('call.relayFailPeer', { reason, name: peerName.value || t('message.userFallback', { n: peerId.value }) }),
    }
    return
  }
  relayFailNotice.value = {
    before: t('call.relayFailSelfBefore', { reason }),
    linkText: t('call.natTestLink'),
    linkUrl: t('call.natTestLink'),
    after: t('call.relayFailSelfAfter'),
  }
}

/** 两端诊断齐了（或对端超时未答复）后结算最终提示：只在这里弹一次责任划分文案。 */
function finalizeRelayFailure(): void {
  if (relayFailNotice.value) return
  if (finalDiagTimer) { clearTimeout(finalDiagTimer); finalDiagTimer = null }
  clearRelayRetryText()
  const verdict = resolveRelayFailure(ownFinalDiag ?? {}, peerFinalDiag, props.selfId, peerId.value)
  showRelayFailureNotice(verdict)
  // 结束通话：双方最终都会挂断；提示卡片独立于通话浮窗，挂断后仍在页面上
  if (state.value === 'connecting' || state.value === 'active') finish('error', true)
}

/** 第 10 次也失败：采集本端诊断（能否拿到 TURN 中继），发给对端并等它的诊断后结算。 */
async function beginFinalRelayDiag(reason: RelayFailReason): Promise<void> {
  if (finalDiagPhase) return
  finalDiagPhase = true
  const probe = await probeRelaySupport()
  const score = probe.hasRelay ? Math.max(1, 1000 - Math.min(probe.relayMs, 10000)) : 0
  ownFinalDiag = { hasRelay: probe.hasRelay, relayMs: probe.relayMs, reason, score }
  postCallDiag({ phase: 'final', attempt: MAX_RELAY_RETRIES, reason, hasRelay: probe.hasRelay, relayMs: probe.relayMs, score })
  if (peerFinalDiag) { finalizeRelayFailure(); return }
  finalDiagTimer = setTimeout(() => { finalDiagTimer = null; finalizeRelayFailure() }, 4000)
}

/**
 * SFU（服务器中转）连接失败回调：先收掉坏掉的会话，前 9 次只提示「正在重试 n/10」
 * （本端 toast + call.diag 通知对端一起看到进度），第 10 次仍失败才进入最终责任提示。
 */
function onSfuFailure(reason: string): void {
  if (state.value === 'ended' || state.value === 'idle') return
  if (finalDiagPhase || retryingSfu) return
  closeSfuSession()
  const code = normalizeRelayReason(reason)
  if (relayAttempt >= MAX_RELAY_RETRIES) {
    void beginFinalRelayDiag(code)
    return
  }
  relayAttempt += 1
  const attempt = relayAttempt
  // 重试进度只更新浮窗状态栏（不弹 toast），避免每次重试都打扰用户；最终 10 次都失败才弹卡片
  setRelayRetryText(t('call.sfuRetrying', { n: attempt, max: MAX_RELAY_RETRIES }))
  postCallDiag({ phase: 'retry', attempt, reason: code })
  retryingSfu = true
  // connecting 阶段每次重试都重新计时：否则 10 次重试还没跑完就被 30 秒兜底结束通话
  if (state.value === 'connecting') armConnectingTimer()
  relayRetryTimer = setTimeout(() => {
    relayRetryTimer = null
    retryingSfu = false
    if (state.value !== 'connecting' && state.value !== 'active') return
    if (!isSfuMode() || !sfuToken.value) return
    sfuStarted = false
    maybeStartSfu()
  }, Math.min(300 * attempt, 1500))
}

/** 尝试启动 SFU：需要令牌已到、当前仍在 connecting / active 且尚未发起。 */
function maybeStartSfu() {
  // connecting：初次接通；active：通话中切到视频后服务端重发令牌（applySwitch 已重建 SFU 状态）。
  if (sfuStarted || (state.value !== 'connecting' && state.value !== 'active') || !isSfuMode()) return
  if (!sfuToken.value) return
  sfuStarted = true
  void startSfu().then((result) => {
    // true=已建立；false=被取消（挂断/超时）；字符串=失败原因码
    if (typeof result === 'string') onSfuFailure(result)
  })
}

async function startSfu(): Promise<boolean | RelayFailReason> {
  if (!localStream.value || !sfuUrl.value) return false
  // 令牌绑定 callId：没有令牌不连 SFU（SFU 服务端也会拒绝无令牌连接）。
  if (!sfuToken.value) return false
  // 每次建立前创建一个可取消的句柄：通话挂断/超时时 cleanup() 会 abort，
  // 让仍在握手中的 WebSocket/PeerConnection 立刻关闭，避免泄漏与持续推流。
  if (sfuAbort) sfuAbort.abort()
  const abort = new AbortController()
  sfuAbort = abort
  try {
    const session = await connectSfu(
      sfuRoomUrl(sfuUrl.value, sfuToken.value),
      localStream.value,
      (remote) => {
        // 视频通话的 SFU 回传流由 <video> 元素播放（其自带音轨），只挂 remoteVideo，
        // 不能再同时挂 remoteAudio，否则同一音轨会被播两次；语音通话（强制中继回落到
        // SFU）则挂到隐藏的 <audio>。
        // remote 是 SFU 会话内固定的那一个 MediaStream（音视频轨都在里面）。
        remoteStream.value = remote
        if (mediaType.value === 'audio') attachRemoteStream(remoteAudio.value, remote)
        else attachRemoteStream(remoteVideo.value, remote)
      },
      (st, detail) => {
        // 已结束/已挂断后迟到的 connected 不处理（enterActive 自身也做状态守卫）。
        if (state.value === 'ended' || state.value === 'idle') return
        if (st === 'connected') {
          if (sfuAttemptTimer) { clearTimeout(sfuAttemptTimer); sfuAttemptTimer = null }
          // 接通即把重试计数归零：通话中再次掉线时重新从第 1 次开始重试
          relayAttempt = 0
          retryingSfu = false
          clearRelayRetryText()
          enterActive()
        } else if (st === 'failed') {
          onSfuFailure(detail ?? 'unknown')
        }
      },
      // 关键：SFU 媒体通道不再强制走 TURN 中继（forceRelay=false）。SFU 有公网 host 候选，
      // 直连优先、TURN 只作为兜底候选；强制中转会让音视频多绕一跳同机 coturn（带宽翻倍、
      // 排队延迟升高），是之前「声音正常但视频延迟很高 / 一方画面糊住」的主因之一。
      { iceServers: iceServers.value, forceRelay: false, signal: abort.signal },
    )
    // 握手期间通话已被挂断/超时：立刻关掉这条刚建立的会话，不能留着继续推流。
    if (abort.signal.aborted || state.value === 'ended' || state.value === 'idle') {
      session.close()
      return false
    }
    sfuSession = session
    // 应用当前画质档位（采集分辨率 + 发送码率上限）：中转链路带宽有限时避免视频把链路塞满
    void applyActiveQuality()
    // 通话中重连成功（state 已是 active）不会走 enterActive：这里把中转信息上报续上
    if (state.value === 'active' && isSfuMode()) {
      route.value = 'relay'
      stopTransportPolling()
      reportSfuTransport()
      transportTimer = setInterval(reportSfuTransport, 5000)
      if (!qualityTimer) startQualityMonitor()
    }
    // 单次尝试超时兜底：SFU 没下发 offer / ICE 一直连不上时 10 秒后记为本次失败
    if (sfuAttemptTimer) clearTimeout(sfuAttemptTimer)
    sfuAttemptTimer = setTimeout(() => {
      sfuAttemptTimer = null
      if (session.rtc?.connectionState === 'connected') return
      onSfuFailure('timeout')
    }, SFU_ATTEMPT_TIMEOUT)
    return true
  } catch (e) {
    if (abort.signal.aborted) return false
    const message = e instanceof Error ? e.message : ''
    return message.includes('超时') ? 'timeout' : 'ws'
  } finally {
    if (sfuAbort === abort) sfuAbort = null
  }
}

interface CallQuotaPayload {
  exempt?: boolean
  // 兼容旧字段（语音维度）
  remainingSeconds?: number
  voice?: { limitMinutes: number; usedSeconds: number; remainingSeconds: number; unlimited: boolean }
  video?: { limitMinutes: number; usedSeconds: number; remainingSeconds: number; unlimited: boolean }
}

async function loadCallQuota() {
  try {
    const data = await http.get<CallQuotaPayload>('/call/quota')
    // 按当前媒体类型取对应维度的剩余秒数；unlimited 或豁免时为 null（不限时长）。
    const dim = mediaType.value === 'video' ? data.video : data.voice
    if (data.exempt || !dim || dim.unlimited) {
      quotaRemaining.value = null
    } else {
      quotaRemaining.value = dim.remainingSeconds
    }
  } catch {
    quotaRemaining.value = null
  }
}

/**
 * 从 RTCPeerConnection 的统计里读出当前选中的候选对，推导连接路线。
 *
 * 选中的候选对由 selectedCandidatePairId（现代浏览器）或 candidatePair 的
 * state === 'succeeded' 给出；两端 candidate 的 candidateType 决定路线。
 */
/**
 * 上报当前媒体连接的传输信息（后台「通话管理」展示用）：
 * 协议 / 端口 / 候选类型 / 中转类型（turn / sfu / none）。
 */
function reportTransport(info: { protocol: 'udp' | 'tcp' | ''; port: number; candidateType: 'host' | 'srflx' | 'prflx' | 'relay' | ''; relayKind: 'turn' | 'sfu' | 'none' | '' }) {
  if (state.value !== 'active' || !callId.value) return
  post({
    type: 'call.transport',
    callId: callId.value,
    protocol: info.protocol,
    port: info.port,
    candidateType: info.candidateType,
    relayKind: info.relayKind,
  })
}

async function refreshRoute() {
  if (!pc) return
  try {
    const stats = await pc.getStats()
    let pairId: string | null = null
    const pairs: Record<string, { localId?: string; remoteId?: string; state?: string; nominated?: boolean }> = {}
    const candidates: Record<string, { candidateType?: string }> = {}
    stats.forEach((report: { id: string; type: string; [k: string]: unknown }) => {
      if (report.type === 'transport') {
        const sel = report.selectedCandidatePairId
        if (typeof sel === 'string' && sel) pairId = sel
      } else if (report.type === 'candidate-pair') {
        pairs[report.id] = report as never
        if (report.nominated === true || report.state === 'succeeded') {
          if (!pairId) pairId = report.id
        }
      } else if (report.type === 'local-candidate' || report.type === 'remote-candidate') {
        candidates[report.id] = report as never
      }
    })
    if (!pairId) {
      route.value = null
      return
    }
    const pair = pairs[pairId]
    const local = pair?.localId ? candidates[pair.localId] : undefined
    const remote = pair?.remoteId ? candidates[pair.remoteId] : undefined
    route.value = classifyRoute(local?.candidateType, remote?.candidateType)
    // 后台「通话管理」展示：协议 / 端口 / 候选类型 / 中转类型（relay 即 TURN）
    const t = classifyTransport(stats)
    if (t) reportTransport(t)
  } catch {
    route.value = null
  }
}

/** SFU 模式没有本地 pc 的候选对：固定按 wss（tcp/443）上报，中转类型为 sfu。 */
function reportSfuTransport() {
  if (state.value !== 'active') return
  let port = 443
  try {
    const u = new URL(sfuUrl.value.replace(/^wss:/, 'https:').replace(/^ws:/, 'http:'))
    port = u.port ? Number(u.port) : (u.protocol === 'https:' ? 443 : 80)
  } catch {
    // 解析失败用 443
  }
  reportTransport({ protocol: 'tcp', port, candidateType: 'relay', relayKind: 'sfu' })
}

function startRoutePolling() {
  stopRoutePolling()
  void refreshRoute()
  routeTimer = setInterval(() => { void refreshRoute() }, 3000)
}

function stopRoutePolling() {
  if (routeTimer) { clearInterval(routeTimer); routeTimer = null }
  if (transportTimer) { clearInterval(transportTimer); transportTimer = null }
}

function stopTransportPolling() {
  if (transportTimer) { clearInterval(transportTimer); transportTimer = null }
}

const routeText = computed(() => {
  const key = routeLabelKey(route.value)
  return key ? t(key as 'call.routeLan') : ''
})

/** 当前媒体类型的时长单位文案（语音/视频）。 */
function quotaUnit(): 'voice' | 'video' {
  return mediaType.value === 'video' ? 'video' : 'voice'
}

/** 按当前媒体类型取提示文案的 i18n key。 */
function quotaKey(kind: 'warn30' | 'warn10' | 'exhausted' | 'countdown'): string {
  return `call.${quotaUnit()}${kind}` as string
}

function checkCallQuota() {
  const remaining = quotaRemaining.value
  if (remaining === null) return
  const left = remaining - elapsed.value
  if (left <= 0) {
    quotaExhausted.value = true
    emit('error', t(quotaKey('exhausted') as 'call.quotaExhausted'))
    finish('quota')
    return
  }
  if (left <= 600 && !quotaWarned10.value) {
    quotaWarned10.value = true
    emit('error', t(quotaKey('warn10') as 'call.quotaWarn10'))
    return
  }
  if (left <= 1800 && !quotaWarned30.value) {
    quotaWarned30.value = true
    emit('error', t(quotaKey('warn30') as 'call.quotaWarn30'))
    return
  }
  // 视频通话剩余 10 分钟起：每 15 秒提示一次实时剩余时长（实时更新 m:ss）。
  if (mediaType.value === 'video' && left <= 600 && elapsed.value % 15 === 0) {
    emit('error', t('call.videoWarn10', { time: formatQuotaLeft(left) }))
  }
}

/** 把剩余秒数格式化成 m:ss（用于 10 分钟倒计时提示）。 */
function formatQuotaLeft(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds))
  const m = Math.floor(s / 60)
  return `${m}:${String(s % 60).padStart(2, '0')}`
}

/**
 * 通话进行中每 15 秒把已产生的时长上报到服务端（按语音/视频分别累计）。
 * 用户强退或断线时，服务端仍能拿到大致已用时长，避免只在挂断时结算漏计。
 */
function reportCallUsageTick() {
  if (state.value !== 'active') return
  const delta = elapsed.value - quotaReported
  if (delta <= 0) return
  quotaReported = elapsed.value
  // 经 WS 上报已用秒数：服务端记录去重表，挂断结算时扣除已上报部分避免重复计数。
  post({ type: 'call.usage', callId: callId.value, seconds: delta })
  void http
    .post('/call/usage', { seconds: delta, mediaType: mediaType.value })
    .catch(() => { /* 上报失败不打断通话，挂断时服务端会按已上报差额结算 */ })
}

async function getMedia(): Promise<boolean> {
  try {
    // 已采集过就复用：主叫在 startCall 的手势内先拿到了媒体，
    // 被叫接听时则在 accept 的手势内采集，这里不会重复弹权限。
    if (!localStream.value) {
      if (!navigator.mediaDevices?.getUserMedia) {
        throw new DOMException('unsupported', 'NotSupportedError')
      }
      localStream.value = await navigator.mediaDevices.getUserMedia({
        audio: true,
        // 视频按当前画质档位采集（默认 360P；720P / 管理员 1080P），音频不受影响
        video: mediaType.value === 'video' ? videoConstraintsFor(activeTier.value) : false,
      })
    }
    // 摄像头轨标记为 'motion'：限码率时编码器优先保帧率 / 运动流畅，而不是抠静态细节
    for (const track of localStream.value.getVideoTracks()) markMotionHint(track)
    if (localVideo.value) localVideo.value.srcObject = localStream.value
    if (pc) {
      for (const track of localStream.value.getTracks()) {
        if (!pc.getSenders().some((s) => s.track === track)) pc.addTrack(track, localStream.value)
      }
    }
    return true
  } catch (err) {
    // 按 DOMException.name 区分「拒绝授权 / 没有设备 / 被占用 / 非 HTTPS」，
    // 笼统的「无法访问麦克风与摄像头」会让用户不知道该怎么处理。
    emit('error', t(`call.${classifyMediaError(err)}` as 'call.micDenied'))
    finish('error', true)
    return false
  }
}

async function flushPendingIce() {
  if (!pc || !pc.remoteDescription) return
  while (pendingIce.length) {
    try { await pc.addIceCandidate(pendingIce.shift()!) } catch { /* 过期 candidate 忽略 */ }
  }
}

function cleanup() {
  if (elapsedTimer) { clearInterval(elapsedTimer); elapsedTimer = null }
  if (quotaReportTimer) { clearInterval(quotaReportTimer); quotaReportTimer = null }
  // 停掉自动画质采样并把自动档位复位为默认 360P（用户手动选择的偏好保留在本地）
  resetQualityForCall()
  // 清掉中转重试的计时与诊断状态（最终失败提示 relayFailNotice 不清，留给用户手动关闭）
  clearRelayTimers()
  clearRelayRetryText()
  // 每通电话重新拉取 ICE/TURN/SFU 配置，不复用上一通的凭据与回落状态
  iceServers.value = []
  forceRelay.value = false
  forceRelaySiteOn.value = false
  iceConfigLoaded.value = false
  relayAttempt = 0
  retryingSfu = false
  finalDiagPhase = false
  ownFinalDiag = null
  peerFinalDiag = null
  if (screenTrackTimer) { clearInterval(screenTrackTimer); screenTrackTimer = null }
  if (autoSwitchTimer) { clearInterval(autoSwitchTimer); autoSwitchTimer = null }
  peerVideo.value = null
  localVideoActive.value = false
  switching = false
  screenSharing.value = false
  screenStream?.getTracks().forEach((tr) => tr.stop())
  screenStream = null
  reportCallUsageTick()
  if (incomingTimer) { clearTimeout(incomingTimer); incomingTimer = null }
  if (connectingTimer) { clearTimeout(connectingTimer); connectingTimer = null }
  if (disconnectTimer) { clearTimeout(disconnectTimer); disconnectTimer = null }
  stopRoutePolling()
  route.value = null
  if (sfuAbort) { sfuAbort.abort(); sfuAbort = null }
  sfuSession?.close()
  sfuSession = null
  sfuToken.value = ''
  sfuStarted = false
  localStream.value?.getTracks().forEach((track) => track.stop())
  localStream.value = null
  if (localVideo.value) localVideo.value.srcObject = null
  if (remoteVideo.value) remoteVideo.value.srcObject = null
  if (remoteAudio.value) remoteAudio.value.srcObject = null
  remoteStream.value = null
  p2pRemoteStream = null
  pc?.close()
  pc = null
  pendingIce.length = 0
  peerId.value = 0
  peerName.value = ''
  peerAvatar.value = ''
  isCaller.value = false
  micOn.value = true
  camOn.value = true
}

/** connecting 兜底：30s 未建立连接则自动结束（后端 accept 后会停 60s timer）。 */
function armConnectingTimer() {
  if (connectingTimer) clearTimeout(connectingTimer)
  connectingTimer = setTimeout(() => {
    if (state.value === 'connecting') finish('error')
  }, 30_000)
}

function finish(reason: string, silent = false) {
  if (callId.value) post({ type: 'call.hangup', callId: callId.value })
  cleanup()
  state.value = 'ended'
  callId.value = ''
  // 让结束态短暂展示后回到 idle
  setTimeout(() => { if (state.value === 'ended') state.value = 'idle' }, 1800)
  // silent：调用方已经弹过更具体的提示（如按原因细分的媒体权限错误），不再叠加通用提示
  if (!silent && reason && reason !== 'hangup') emit('error', t(`call.${reason}` as 'call.rejected'))
}

// ===== 通话中媒体类型切换（语音 <-> 视频）及其自动切换 =====
// 本地发起切换：发 call.switch，服务端广播 call.switched 后双方各自重建连接。
let switching = false
function switchTo(target: MediaType) {
  if (state.value !== 'active' || switching) return
  if (target === mediaType.value) return
  switching = true
  post({ type: 'call.switch', callId: callId.value, mediaType: target })
  // 超时兜底：3 秒后若仍没切成功（没收到 switched），解除锁
  setTimeout(() => { switching = false }, 3000)
}

/** 关闭当前媒体通道（P2P pc 与 SFU 会话），保留通话状态与计时，用于切换前重建。 */
function teardownMediaChannel() {
  resetRelayRound()
  stopRoutePolling()
  route.value = null
  if (sfuAbort) { sfuAbort.abort(); sfuAbort = null }
  sfuSession?.close()
  sfuSession = null
  sfuToken.value = ''
  sfuStarted = false
  if (disconnectTimer) { clearTimeout(disconnectTimer); disconnectTimer = null }
  pc?.close()
  pc = null
  pendingIce.length = 0
  if (remoteVideo.value) remoteVideo.value.srcObject = null
  if (remoteAudio.value) remoteAudio.value.srcObject = null
  remoteStream.value = null
  p2pRemoteStream = null
}

/** 按目标媒体类型重建本地媒体与连接（在 call.switched 后由双方执行）。 */
async function applySwitch(target: MediaType) {
  if (state.value !== 'active' && state.value !== 'connecting') return
  teardownMediaChannel()
  mediaType.value = target
  // 切到视频：打开摄像头（若当前没有视频轨）；切到语音：停掉视频轨
  try {
    if (target === 'video') {
      if (!localStream.value?.getVideoTracks().length) {
        const cam = await navigator.mediaDevices.getUserMedia({ video: videoConstraintsFor(activeTier.value) })
        const vt = cam.getVideoTracks()[0]
        markMotionHint(vt)
        if (vt && localStream.value) localStream.value.addTrack(vt)
      }
      camOn.value = true
    } else {
      screenSharing.value = false
      screenStream?.getTracks().forEach((tr) => tr.stop())
      screenStream = null
      for (const vt of localStream.value?.getVideoTracks() ?? []) {
        vt.stop()
        localStream.value?.removeTrack(vt)
      }
      camOn.value = false
    }
  } catch {
    /* 取摄像头失败时保留原状：下面连接会失败，走统一错误提示 */
  }
  if (localVideo.value) localVideo.value.srcObject = mediaType.value === 'video' ? localStream.value : null
  if (mediaType.value === 'video') ensureLocalPreviewPlaying()
  // 语音切换需要最新的 ICE 配置（TURN 凭据），重新拉一次；强制中继不可用时按原因处理。
  // 站点强制中继开启（语音统一走 SFU）时不重复拉配置（网关慢时每次要等好几秒），沿用 SFU。
  if (target === 'audio' && !forceRelaySiteOn.value) {
    iceServers.value = []
    iceConfigLoaded.value = false
    if (!(await loadIceConfig())) {
      finish('error', true)
      return
    }
  }
  // 本地视频状态随媒体类型变化：同步并通知对端（自动切换判断依据）
  localVideoActive.value = screenSharing.value || (mediaType.value === 'video' && camOn.value)
  notifyVideoState()
  // 切到视频：按当前画质档位应用采集 / 码率并启动自动画质监测；切到语音：停监测、自动档位复位
  if (target === 'video') {
    startQualityMonitor()
  } else {
    stopQualityMonitor()
    autoQuality.reset()
    autoTier.value = DEFAULT_AUTO_TIER
  }
  // 走 SFU 的视频通话：等待服务端下发新的 call.sfu 令牌（call.switched 后紧跟）
  if (isSfuMode()) return
  // P2P（或语音）：主叫重新发起 offer，被叫等 offer 后应答（与初次接通一致）
  if (isCaller.value) {
    if (!createPC()) { failSwitch(); return }
    try {
      const offer = await pc!.createOffer()
      await pc!.setLocalDescription(offer)
      if (!post({ type: 'call.offer', callId: callId.value, sdp: JSON.stringify(offer) })) failSwitch()
    } catch {
      failSwitch()
    }
  }
  // 被叫：准备收 offer（createPC 在收到 offer 时按需创建）
  armConnectingTimer()
}

function failSwitch() {
  emit('error', t('call.switchFailed'))
}

// 自动切换：双方摄像头/屏幕共享都关闭超过 1 分钟 → 自动语音；一方开启 → 自动视频
// peerVideo 用 null 表示「尚未收到对端状态」：语音通话刚接通时不能凭默认值误判对端在出视频。
const peerVideo = ref<boolean | null>(null)
const localVideoActive = ref(false) // 本地摄像头/屏幕共享是否开启
let autoSwitchTimer: ReturnType<typeof setInterval> | null = null
let autoSwitchCountdown = 0

function notifyVideoState() {
  if (state.value !== 'active') return
  post({ type: 'call.video-state', callId: callId.value, video: localVideoActive.value })
}

function clearAutoSwitchTimer() {
  if (autoSwitchTimer) { clearInterval(autoSwitchTimer); autoSwitchTimer = null }
}

function evaluateAutoSwitch() {
  if (state.value !== 'active') return
  // 语音中：任一方明确开启摄像头/屏幕共享 → 自动转视频（对端未知时不触发）
  if (mediaType.value === 'audio') {
    if (localVideoActive.value || peerVideo.value === true) {
      if (autoSwitchTimer) return
      emit('error', t('call.autoSwitchToVideo'))
      switchTo('video')
    }
    return
  }
  // 视频中：双方都明确关闭摄像头/屏幕共享 → 60 秒后自动转语音（对端未知时不开始倒计时）
  if (localVideoActive.value === false && peerVideo.value === false) {
    if (autoSwitchTimer) return
    autoSwitchCountdown = 60
    emit('error', t('call.autoSwitchToVoiceSoon'))
    autoSwitchTimer = setInterval(() => {
      if (state.value !== 'active' || mediaType.value !== 'video' || localVideoActive.value || peerVideo.value !== false) {
        clearAutoSwitchTimer()
        return
      }
      autoSwitchCountdown -= 1
      if (autoSwitchCountdown <= 0) {
        clearAutoSwitchTimer()
        emit('error', t('call.autoSwitchToVoice'))
        switchTo('audio')
      }
    }, 1000)
  } else {
    clearAutoSwitchTimer()
  }
}

/** 主叫发起通话（由会话侧「视频通话」按钮调用）。 */
async function startCall(toUserId: number, type: MediaType = 'video', convId = 0) {
  if (state.value !== 'idle' || starting) return
  starting = true
  try {
    mediaType.value = type
    resetRelayRound(true)
    resetQualityForCall()
    // 必须在用户手势内申请媒体：iOS Safari 与部分安卓浏览器在 await 网络请求之后
    // 手势会失效，此时再调 getUserMedia 会被直接拒绝（NotAllowedError），
    // 表现就是「无法访问麦克风或摄像头权限」。
    if (!(await getMedia())) return
    // 强制中继不可用：loadIceConfig 已提示具体原因，这里直接收尾退出（不再发起邀请走 P2P）
    if (!(await loadIceConfig())) {
      cleanup()
      state.value = 'idle'
      return
    }
    callId.value = uuid()
    peerId.value = toUserId
    peerName.value = ''
    mediaType.value = type
    isCaller.value = true
    state.value = 'connecting'
    armConnectingTimer()
    const frame: ClientFrame = { type: 'call.invite', callId: callId.value, toUserId, mediaType: type }
    if (convId > 0) frame.convId = convId
    if (!post(frame)) { cleanup(); state.value = 'idle'; callId.value = '' }
  } finally {
    starting = false
  }
}

/** 被叫接听。 */
async function accept() {
  if (state.value !== 'incoming' || accepting) return
  const targetCallId = callId.value
  accepting = true
  // 接听即撤销响铃超时：否则邀请后第 60 秒旧定时器会把已接通的通话当成「无人接听」挂断
  // （画面正常、通话中，却突然弹「无人接听」并结束，通话记录时长停在 60 秒内）
  if (incomingTimer) { clearTimeout(incomingTimer); incomingTimer = null }
  resetRelayRound(true)
  resetQualityForCall()
  try {
    // 先申请媒体（仍在用户手势内），再拉 ICE 配置：顺序反过来会让
    // iOS Safari / 部分安卓浏览器因手势过期而拒绝授权。
    if (!(await getMedia())) {
      if (state.value !== 'incoming' || callId.value !== targetCallId) cleanup()
      return
    }
    const configOk = await loadIceConfig()
    // 等待 ICE 配置 / 权限弹窗期间对方可能已挂断或自己点了拒绝
    if (state.value !== 'incoming' || callId.value !== targetCallId) {
      cleanup()
      return
    }
    if (!configOk) {
      // 强制中继不可用：loadIceConfig 已提示具体原因并取消本次通话；拒接让主叫侧也立刻结束
      post({ type: 'call.reject', callId: targetCallId })
      cleanup()
      state.value = 'idle'
      callId.value = ''
      return
    }
    // 视频 + SFU：被叫不建点对点 PC，直接由 SFU 统一收流。
    const sfuMode = isSfuMode()
    if (!sfuMode && !createPC()) {
      cleanup()
      state.value = 'idle'
      callId.value = ''
      return
    }
    state.value = 'connecting'
    armConnectingTimer()
    if (!post({ type: 'call.accept', callId: targetCallId })) {
      cleanup()
      state.value = 'idle'
      callId.value = ''
      return
    }
    // SFU 模式：令牌由服务端随 call.accept 回执下发（call.sfu 帧），到达后 maybeStartSfu() 连接。
  } finally {
    accepting = false
  }
}

function reject() {
  if (state.value !== 'incoming') return
  post({ type: 'call.reject', callId: callId.value })
  cleanup()
  state.value = 'idle'
  callId.value = ''
}

function toggleMic() {
  micOn.value = !micOn.value
  localStream.value?.getAudioTracks().forEach((track) => { track.enabled = micOn.value })
}

function toggleCam() {
  camOn.value = !camOn.value
  localStream.value?.getVideoTracks().forEach((track) => { track.enabled = camOn.value })
  syncLocalVideoActive()
}

/** 根据本地摄像头开关与屏幕共享状态同步「本地是否在出视频」，通知对端并评估自动切换。 */
function syncLocalVideoActive() {
  localVideoActive.value = screenSharing.value || (mediaType.value === 'video' && camOn.value)
  notifyVideoState()
  evaluateAutoSwitch()
}

// ===== 屏幕共享：用 getDisplayMedia 取屏幕流，替换视频轨（P2P 与 SFU 均可）=====
const screenSharing = ref(false)
let screenStream: MediaStream | null = null
let screenTrackTimer: ReturnType<typeof setInterval> | null = null

/** 当前活跃的 RTCPeerConnection（P2P 优先，其次 SFU 底层连接）。 */
function activePeerConnection(): RTCPeerConnection | null {
  return pc ?? sfuSession?.rtc ?? null
}

/** 把本地视频轨替换成新轨（replaceTrack：不需要重新协商 SDP）。 */
async function replaceVideoTrack(next: MediaStreamTrack | null) {
  const conn = activePeerConnection()
  if (!conn) return
  const sender = conn.getSenders().find((s) => s.track?.kind === 'video' || (s.track === null && next !== null))
  if (sender && 'replaceTrack' in sender) {
    try { await sender.replaceTrack(next) } catch { /* 失败忽略：继续用旧轨 */ }
    return
  }
  // 没有现成的 video sender（语音转视频时）：加轨
  if (next && localStream.value) {
    try { conn.addTrack(next, localStream.value) } catch { /* ignore */ }
  }
}

// ===== 视频画质（默认 360P / 可切 720P / 管理员 1080P / 自动按网络环境升降档）=====
const auth = useAuthStore()
/** 管理员与站长（/api/me 把站长归一为 role=admin + owner=true）可选 1080P */
const isAdminUser = computed(() => auth.user?.role === 'admin' || auth.user?.owner === true)
/** 本地保存的原始偏好（可能含管理员专属的 1080P）：实际可选值按角色归一，见 qualityChoice */
const savedQuality = ref<string | null>(readStoredVideoQuality())
const qualityChoice = computed<VideoQualityChoice>(() => normalizeVideoQuality(savedQuality.value, isAdminUser.value))
/** 自动模式当前生效的档位：默认 360P 起步，按网络采样升降 */
const autoTier = ref<VideoTier>(DEFAULT_AUTO_TIER)
const activeTier = computed<VideoTier>(() => tierForChoice(qualityChoice.value, autoTier.value, isAdminUser.value))
const qualityMenuOpen = ref(false)
const qualityLabel = computed(() =>
  qualityChoice.value === 'auto'
    ? `${t('call.qualityAuto')} ${videoTierLabel(activeTier.value)}`
    : videoTierLabel(activeTier.value),
)
const qualityOptions = computed(() =>
  qualityOptionsFor(isAdminUser.value).map((value) => ({
    value,
    label: value === 'auto' ? t('call.qualityAuto') : videoTierLabel(value),
  })),
)
// 点画质菜单以外的地方（含通话浮窗里的视频区域）收起菜单
const qualityBox = ref<HTMLElement | null>(null)
function onDocPointerDown(e: PointerEvent): void {
  if (!qualityMenuOpen.value) return
  const box = qualityBox.value
  if (box && e.target instanceof Node && box.contains(e.target)) return
  qualityMenuOpen.value = false
}
// 页面从后台切回可见：移动端浏览器会把后台期间的 <video> 暂停，回前台后自动续播本地预览
function onDocVisibilityChange(): void {
  if (document.visibilityState === 'visible' && mediaType.value === 'video') ensureLocalPreviewPlaying()
}
onMounted(() => {
  document.addEventListener('pointerdown', onDocPointerDown, true)
  document.addEventListener('visibilitychange', onDocVisibilityChange)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('visibilitychange', onDocVisibilityChange)
})
const autoQuality = new AutoQualityController()
let qualityTimer: ReturnType<typeof setInterval> | null = null
/** 自动画质的采样周期（毫秒）：太短会被瞬时抖动带偏，太长跟随网络变化又太慢 */
const QUALITY_SAMPLE_INTERVAL = 4000

/** 把当前档位的采集约束应用到本地摄像头轨（分辨率 / 帧率实时切换，无需重新协商 SDP）。 */
async function applyCaptureQuality(): Promise<boolean> {
  if (mediaType.value !== 'video' || screenSharing.value) return true
  const track = localStream.value?.getVideoTracks()[0]
  if (!track) return true
  const spec = VIDEO_TIER_SPECS[activeTier.value]
  // 采集分辨率已在目标档位（且不是更高档）就不再重复 applyConstraints，避免接通时画面闪一下
  const settings = track.getSettings?.()
  if (
    settings &&
    typeof settings.width === 'number' &&
    typeof settings.height === 'number' &&
    settings.width <= spec.width &&
    settings.height <= spec.height &&
    settings.height >= spec.height * 0.75
  ) {
    return true
  }
  const constraints = videoConstraintsFor(activeTier.value)
  try {
    await track.applyConstraints(constraints)
    return true
  } catch {
    // 个别浏览器 / 摄像头不支持运行时改约束：重新采集一路摄像头轨并替换
    try {
      const cam = await navigator.mediaDevices.getUserMedia({ video: constraints })
      const next = cam.getVideoTracks()[0]
      if (!next) return false
      markMotionHint(next)
      if (localStream.value) {
        for (const old of localStream.value.getVideoTracks()) {
          localStream.value.removeTrack(old)
          old.stop()
        }
        localStream.value.addTrack(next)
      }
      if (localVideo.value) localVideo.value.srcObject = localStream.value
      // 换了新摄像头轨后本地预览也要重新起播（旧轨已 stop，元素可能停在最后一帧）
      ensureLocalPreviewPlaying()
      await replaceVideoTrack(next)
      return true
    } catch {
      /* 取不到新轨道时保留原轨：只是画质档位没生效，不打断通话 */
      return false
    }
  }
}

/** 把当前档位的发送码率上限写进视频 sender（P2P 与 SFU 通用；受限时优先保帧率）。 */
async function applySenderQuality(): Promise<void> {
  const conn = activePeerConnection()
  const sender = conn?.getSenders().find((s) => s.track?.kind === 'video')
  if (!sender || !('setParameters' in sender)) return
  const spec = VIDEO_TIER_SPECS[activeTier.value]
  try {
    const params = sender.getParameters()
    if (!params.encodings || params.encodings.length === 0) params.encodings = [{}]
    params.encodings[0]!.maxBitrate = spec.maxBitrate
    params.degradationPreference = 'maintain-framerate'
    await sender.setParameters(params)
  } catch {
    /* 个别移动端浏览器不支持 setParameters：沿用默认码率 */
  }
}

/**
 * 应用当前生效档位：改采集分辨率 / 帧率 + 改发送码率上限。
 * 永不 reject（调用点多为 fire-and-forget）：任何异常都在内部消化并返回是否真正生效，
 * 由调用方决定是否回滚档位 / 提示失败，避免出现未处理的 Promise rejection。
 */
async function applyActiveQuality(): Promise<boolean> {
  try {
    const captured = await applyCaptureQuality()
    await applySenderQuality()
    return captured
  } catch (err) {
    console.warn('[call] apply video quality failed:', err)
    return false
  }
}

function stopQualityMonitor(): void {
  if (qualityTimer) { clearInterval(qualityTimer); qualityTimer = null }
}

/** 自动模式周期采样网络状态并升降档；用户手动选定的固定档位不参与自动调整。 */
async function runQualityTick(): Promise<void> {
  if (state.value !== 'active' || mediaType.value !== 'video' || qualityChoice.value !== 'auto') return
  const conn = activePeerConnection()
  if (!conn) return
  const sample = await sampleQuality(conn)
  if (state.value !== 'active' || mediaType.value !== 'video' || qualityChoice.value !== 'auto') return
  const result = autoQuality.update(activeTier.value, sample, Date.now(), isAdminUser.value)
  if (result.tier === activeTier.value) return
  const prevTier = activeTier.value
  autoTier.value = result.tier
  // 先提示再落档：applyConstraints 在个别设备上耗时较久，提示不能拖到之后
  emit(
    'error',
    t(result.direction === 'up' ? 'call.qualityUp' : 'call.qualityDown', { quality: videoTierLabel(result.tier) }),
  )
  const applied = await applyActiveQuality()
  // 约束没真正应用（设备不支持 / 摄像头被占用）：回滚档位并告知失败，避免提示与实际画质不一致
  if (!applied && autoTier.value === result.tier) {
    autoTier.value = prevTier
    emit('error', t('call.qualityFailed'))
  }
}

function startQualityMonitor(): void {
  stopQualityMonitor()
  if (mediaType.value !== 'video') return
  // 接通 / 切换媒体后先把当前档位的码率与采集约束落到新的连接上
  void applyActiveQuality()
  qualityTimer = setInterval(() => { void runQualityTick() }, QUALITY_SAMPLE_INTERVAL)
}

/** 新的一通电话 / 切换媒体类型 / 挂断：停掉采样，自动档位回到默认 360P 并清空迟滞状态。 */
function resetQualityForCall(): void {
  stopQualityMonitor()
  autoQuality.reset()
  autoTier.value = DEFAULT_AUTO_TIER
  qualityMenuOpen.value = false
}

/** 用户在下拉菜单里选择画质（1080P 仅管理员 / 站长可选，普通用户请求会被拒绝并提示）。 */
async function chooseQuality(next: VideoQualityChoice): Promise<void> {
  qualityMenuOpen.value = false
  const normalized = normalizeVideoQuality(next, isAdminUser.value)
  if (normalized !== next) {
    emit('error', t('call.qualityAdminOnly'))
    return
  }
  const changed = qualityChoice.value !== normalized
  savedQuality.value = normalized
  writeStoredVideoQuality(normalized)
  autoQuality.reset()
  autoTier.value = DEFAULT_AUTO_TIER
  if (changed) {
    const tier = tierForChoice(normalized, DEFAULT_AUTO_TIER, isAdminUser.value)
    const quality = normalized === 'auto'
      ? `${t('call.qualityAuto')} ${videoTierLabel(tier)}`
      : videoTierLabel(tier)
    emit('error', t('call.qualityChanged', { quality }))
  }
  if (state.value === 'active' || state.value === 'connecting') {
    const applied = await applyActiveQuality()
    if (!applied && mediaType.value === 'video') emit('error', t('call.qualityFailed'))
    if (mediaType.value === 'video' && !qualityTimer) startQualityMonitor()
  }
}

async function startScreenShare(): Promise<boolean> {
  try {
    if (!navigator.mediaDevices?.getDisplayMedia) throw new DOMException('unsupported', 'NotSupportedError')
    const ds = await navigator.mediaDevices.getDisplayMedia({ video: true, audio: false })
    const track = ds.getVideoTracks()[0]
    if (!track) return false
    screenStream = ds
    screenSharing.value = true
    syncLocalVideoActive()
    // 本地预览切成屏幕流
    if (localVideo.value) localVideo.value.srcObject = ds
    // 把屏幕轨替换到对端连接
    await replaceVideoTrack(track)
    // 用户通过浏览器 UI 停止共享时（track ended）自动切回摄像头
    track.addEventListener('ended', () => { void stopScreenShare(true) })
    // 音轨保持原有麦克风：把麦克风轨放进 localStream，本地预览 srcObject 换回后仍能听到对方
    return true
  } catch {
    emit('error', t('call.screenShareFailed'))
    return false
  }
}

async function stopScreenShare(restoreCamera = true) {
  if (!screenSharing.value) return
  screenSharing.value = false
  syncLocalVideoActive()
  if (screenTrackTimer) { clearInterval(screenTrackTimer); screenTrackTimer = null }
  screenStream?.getTracks().forEach((tr) => tr.stop())
  screenStream = null
  if (!restoreCamera) {
    await replaceVideoTrack(null)
    return
  }
  // 切回摄像头：重新取一路摄像头视频
  try {
    const cam = await navigator.mediaDevices.getUserMedia({ video: videoConstraintsFor(activeTier.value) })
    const camTrack = cam.getVideoTracks()[0]
    markMotionHint(camTrack)
    if (camTrack && localStream.value) {
      for (const old of localStream.value.getVideoTracks()) {
        localStream.value.removeTrack(old)
        old.stop()
      }
      localStream.value.addTrack(camTrack)
    }
    if (localVideo.value) localVideo.value.srcObject = localStream.value
    // 切回摄像头后本地预览重新起播（屏幕共享期间元素绑的是屏幕流）
    ensureLocalPreviewPlaying()
    await replaceVideoTrack(camTrack ?? null)
  } catch {
    await replaceVideoTrack(null)
  }
}

function toggleScreenShare() {
  if (screenSharing.value) void stopScreenShare(true)
  else void startScreenShare()
}

/** 接收服务端下发的 call.* 帧（由 ChatLayout 的 ws.onFrame 旁路驱动）。 */
async function handleFrame(frame: ServerFrame) {
  const shouldHandle = shouldHandleFrame(frame, {
    callId: callId.value,
    state: state.value,
    isCaller: isCaller.value,
    selfId: props.selfId,
    hasPeerConnection: !!pc,
  })
  if (!shouldHandle) return
  switch (frame.type) {
    case 'call.incoming': {
      if (state.value !== 'idle') {
        post({ type: 'call.reject', callId: frame.callId })
        return
      }
      callId.value = frame.callId
      peerId.value = frame.fromUserId
      peerName.value = frame.nickname ?? ''
      peerAvatar.value = frame.avatar ?? ''
      mediaType.value = normalizeMediaType(frame.mediaType)
      isCaller.value = false
      state.value = 'incoming'
      // 响铃 60 秒无人接听自动结束；回调里再判一次状态，避免接听后旧定时器误把通话结束
      incomingTimer = setTimeout(() => {
        incomingTimer = null
        if (state.value === 'incoming') finish('timeout')
      }, 60_000)
      break
    }
    case 'call.busy':
      cleanup(); state.value = 'idle'; emit('error', t('call.busy'))
      break
    case 'call.rejected':
      cleanup(); state.value = 'idle'; emit('error', t('call.rejected'))
      break
    case 'call.sfu': {
      // 服务端签发的 SFU 房间令牌（绑定 callId）；视频通话在 connecting 阶段据此连接 SFU。
      if (typeof frame.token !== 'string' || !frame.token) break
      sfuToken.value = frame.token
      maybeStartSfu()
      break
    }
    case 'call.switched': {
      // 服务端广播：通话已切换媒体类型（语音 <-> 视频），双方各自重建连接。
      switching = false
      if (frame.mediaType === mediaType.value) break
      // 切换后对端状态需重新上报（避免用旧媒体类型的筹码误判自动切换）
      peerVideo.value = null
      clearAutoSwitchTimer()
      void applySwitch(normalizeMediaType(frame.mediaType)).then(() => {
        if (state.value === 'active') {
          // 切换完成后提示「切换完毕！线路：{具体线路}」
          setTimeout(() => {
            const key = routeLabelKey(route.value)
            const line = key ? t(key as 'call.routeLan') : t('call.routeTitle')
            emit('error', t('call.switchDone', { line }))
          }, 1200)
        }
      })
      break
    }
    case 'call.peer-state': {
      // 对端上报的摄像头/屏幕共享状态变化（自动切换媒体类型用）
      peerVideo.value = frame.video === true
      evaluateAutoSwitch()
      break
    }
    case 'call.diag': {
      // 对端服务器中转（SFU）连接失败的进度 / 最终诊断（服务端定向转发）
      if (frame.fromUserId === props.selfId) break
      if (frame.phase === 'retry') {
        if (state.value === 'connecting' || state.value === 'active') {
          // 对端重试也只更新状态栏文字，不弹 toast
          setRelayRetryText(t('call.peerSfuRetrying', { n: frame.attempt, max: MAX_RELAY_RETRIES }))
        }
        break
      }
      peerFinalDiag = {
        hasRelay: frame.hasRelay,
        relayMs: frame.relayMs,
        score: frame.score,
        reason: frame.reason,
      }
      if (!finalDiagPhase) {
        // 对端 10 次都失败了、本端还在重试或已接通：补一份本端诊断再统一结算责任提示
        finalDiagPhase = true
        void (async () => {
          const connected = state.value === 'active'
          const probe = connected ? { hasRelay: true, relayMs: 100 } : await probeRelaySupport()
          ownFinalDiag = {
            hasRelay: probe.hasRelay,
            relayMs: probe.relayMs,
            reason: connected ? 'timeout' : normalizeRelayReason(frame.reason),
            score: connected ? 100000 : probe.hasRelay ? Math.max(1, 1000 - Math.min(probe.relayMs, 10000)) : 0,
          }
          finalizeRelayFailure()
        })()
      } else if (ownFinalDiag) {
        finalizeRelayFailure()
      }
      break
    }
    case 'call.accepted': {
      if (incomingTimer) { clearTimeout(incomingTimer); incomingTimer = null }
      if (!(await getMedia())) break
      state.value = 'connecting'
      armConnectingTimer()
      // 视频通话且站长配置了 SFU：由 SFU 统一收流（SDP 由 SFU 下发 offer）。
      // 令牌由服务端随后下发（call.sfu 帧），到达后 maybeStartSfu() 建立连接。
      if (isSfuMode()) break
      if (!createPC()) break
      const offer = await pc!.createOffer()
      await pc!.setLocalDescription(offer)
      // 目标设备由服务端按 callId 推导，不再传 toSid
      if (!post({ type: 'call.offer', callId: callId.value, sdp: JSON.stringify(offer) })) finish('error')
      break
    }
    case 'call.offer': {
      // SDP 是对端经服务端原文转发的字符串：坏包结束通话，不让异常悬挂
      const remote = safeParseJson<RTCSessionDescriptionInit>(frame.sdp)
      if (!remote) { finish('error'); break }
      await pc!.setRemoteDescription(remote)
      await flushPendingIce()
      const answer = await pc!.createAnswer()
      await pc!.setLocalDescription(answer)
      if (!post({ type: 'call.answer', callId: callId.value, sdp: JSON.stringify(answer) })) finish('error')
      break
    }
    case 'call.answer': {
      const remote = safeParseJson<RTCSessionDescriptionInit>(frame.sdp)
      if (!remote) { finish('error'); break }
      await pc!.setRemoteDescription(remote)
      await flushPendingIce()
      break
    }
    case 'call.ice': {
      // 坏 candidate 只丢弃不挂断：丢个别 ICE 不影响已有连接
      const candidate = safeParseJson<RTCIceCandidateInit>(frame.candidate)
      if (!candidate) break
      if (pc!.remoteDescription) await pc!.addIceCandidate(candidate)
      else pendingIce.push(candidate)
      break
    }
    case 'call.ended': {
      cleanup()
      callId.value = ''
      // 挂断/断线也短暂展示「通话已结束」面板，与主动挂断的收尾一致；
      // accepted-elsewhere 只终止响铃（通话并未结束），不进结束面板。
      const p = endedPresentation(frame.reason)
      if (p.panel) {
        state.value = 'ended'
        setTimeout(() => { if (state.value === 'ended') state.value = 'idle' }, 1800)
      } else {
        state.value = 'idle'
      }
      if (p.toast) emit('error', t(p.toast as 'call.rejected'))
      break
    }
  }
}

function onWsDisconnect() {
  if (state.value === 'idle') return
  cleanup()
  state.value = 'idle'
  callId.value = ''
}

onBeforeUnmount(cleanup)
defineExpose({ handleFrame, startCall, onWsDisconnect })
</script>

<template>
  <Teleport :to="callWindow.target.value">
    <!-- 来电弹窗 -->
    <div v-if="state === 'incoming'" class="call-overlay" role="dialog" aria-modal="true" :aria-label="t('call.incoming')">
      <div class="call-card mc-elev-3">
        <div class="call-card__icon">
          <CameraIcon v-if="mediaType === 'video'" size="32px" />
          <CallIcon v-else size="32px" />
        </div>
        <p class="call-card__label">{{ statusText }}</p>
        <h3 class="call-card__name">{{ peerName || t('message.userFallback', { n: peerId }) }}</h3>
        <div class="call-card__actions">
          <UiButton theme="danger" shape="circle" size="large" :aria-label="t('call.reject')" @click="reject">
            <template #icon><CallOffIcon size="20px" /></template>
          </UiButton>
          <UiButton theme="success" shape="circle" size="large" :aria-label="t('call.accept')" @click="accept">
            <template #icon><CameraIcon v-if="mediaType === 'video'" size="20px" /><CallIcon v-else size="20px" /></template>
          </UiButton>
        </div>
      </div>
    </div>

    <!-- 通话中悬浮窗：可拖动（顶部拖动条），四角可调大小 -->
    <div
      v-else-if="state === 'connecting' || state === 'active'"
      class="call-float mc-elev-3"
      :class="{ 'call-float--video': mediaType === 'video' }"
      :style="floating.style()"
    >
      <!-- 拖动条：按住拖动整个浮窗 -->
      <div class="call-float__drag" :title="t('call.dragWindow')" @pointerdown="floating.startDrag">
        <span class="call-float__drag-grip" aria-hidden="true" />
      </div>
      <!-- 四角调整大小手柄 -->
      <span class="call-float__resize call-float__resize--nw" @pointerdown="floating.startResize('nw', $event)" />
      <span class="call-float__resize call-float__resize--ne" @pointerdown="floating.startResize('ne', $event)" />
      <span class="call-float__resize call-float__resize--sw" @pointerdown="floating.startResize('sw', $event)" />
      <span class="call-float__resize call-float__resize--se" @pointerdown="floating.startResize('se', $event)" />
      <!-- 视频通话：远端 + 本地预览 -->
      <div v-if="mediaType === 'video'" class="call-float__videos">
        <video ref="remoteVideo" class="call-float__remote" autoplay playsinline data-call-video @click="onRemoteVideoClick" />
        <video ref="localVideo" class="call-float__local" autoplay playsinline muted data-call-video @click="onLocalVideoClick" />
      </div>
      <!-- 语音通话：无视频画面，展示对方头像 + 状态 -->
      <div v-else class="call-float__voice">
        <AvatarBadge :name="peerName || t('message.userFallback', { n: peerId })" :src="peerAvatar" :color="'var(--td-brand-color)'" :size="64" />
        <span class="call-float__voice-label">{{ t('call.incomingAudio') }}</span>
      </div>
      <!-- 语音模式下播放远端声音 -->
      <audio v-if="mediaType === 'audio'" ref="remoteAudio" autoplay />
      <div class="call-float__bar">
        <!-- 第一行：状态 / 线路 / 剩余时长（可换行，窄屏不挤占操作按钮）-->
        <div class="call-float__meta">
          <span class="call-float__status">{{ statusText }}</span>
        <span v-if="routeText" class="call-float__route" :title="t('call.routeTitle')">{{ routeText }}</span>
          <span
            v-if="quotaCountdown"
            class="call-float__countdown"
            :class="{ 'is-near': quotaCountdownNear }"
            :title="t('call.quotaRemaining')"
          >
            {{ t('call.quotaRemaining') }} {{ quotaCountdown }}
          </span>
        </div>
        <!-- 第二行：画质与操作按钮（自动换行，手机窄屏上挂断按钮也始终可见）-->
        <div class="call-float__actions">
        <!-- 视频画质：自动（默认 360P 按网络自适应）/ 360P / 720P / 1080P（仅管理员）-->
        <div v-if="mediaType === 'video'" ref="qualityBox" class="call-float__quality">
          <button
            type="button"
            class="call-float__quality-btn"
            :title="t('call.qualityTitle')"
            aria-haspopup="listbox"
            :aria-expanded="qualityMenuOpen"
            @click="qualityMenuOpen = !qualityMenuOpen"
          >
            {{ qualityLabel }}
          </button>
          <div
            v-if="qualityMenuOpen"
            class="call-float__quality-menu"
            role="listbox"
            :aria-label="t('call.qualityTitle')"
          >
            <button
              v-for="opt in qualityOptions"
              :key="opt.value"
              type="button"
              role="option"
              class="call-float__quality-item"
              :class="{ 'is-active': qualityChoice === opt.value }"
              :aria-selected="qualityChoice === opt.value"
              @click="chooseQuality(opt.value)"
            >
              {{ opt.label }}
            </button>
          </div>
        </div>
        <UiButton variant="text" shape="circle" size="small" :aria-label="micOn ? t('call.micOff') : t('call.micOn')" @click="toggleMic">
          <template #icon><MicrophoneIcon v-if="micOn" size="18px" /><SoundMuteIcon v-else size="18px" /></template>
        </UiButton>
        <UiButton v-if="mediaType === 'video'" variant="text" shape="circle" size="small" :aria-label="camOn ? t('call.camOff') : t('call.camOn')" @click="toggleCam">
          <template #icon><CameraIcon v-if="camOn" size="18px" /><CameraOffIcon v-else size="18px" /></template>
        </UiButton>
        <UiButton
          v-if="mediaType === 'video'"
          variant="text"
          shape="circle"
          size="small"
          :aria-label="screenSharing ? t('call.screenShareStop') : t('call.screenShare')"
          :title="screenSharing ? t('call.screenShareStop') : t('call.screenShare')"
          @click="toggleScreenShare"
        >
          <template #icon><DesktopIcon size="18px" /></template>
        </UiButton>
        <!-- 语音 <-> 视频 手动切换 -->
        <UiButton
          v-if="mediaType === 'audio'"
          variant="text"
          shape="circle"
          size="small"
          :aria-label="t('call.switchToVideo')"
          :title="t('call.switchToVideo')"
          @click="switchTo('video')"
        >
          <template #icon><CameraIcon size="18px" /></template>
        </UiButton>
        <UiButton
          v-else
          variant="text"
          shape="circle"
          size="small"
          :aria-label="t('call.switchToAudio')"
          :title="t('call.switchToAudio')"
          @click="switchTo('audio')"
        >
          <template #icon><CallIcon size="18px" /></template>
        </UiButton>
        <UiButton theme="danger" shape="circle" size="small" :aria-label="t('call.hangup')" @click="finish('hangup')">
          <template #icon><CallOffIcon size="18px" /></template>
        </UiButton>
        </div>
      </div>
    </div>

    <!-- 结束提示 -->
    <div v-else-if="state === 'ended'" class="call-toast" role="status">{{ t('call.ended') }}</div>

    <!-- 服务器中转连接失败（重试 10 次仍失败）的最终提示：挂断后仍保留，需用户手动关闭 -->
    <div v-if="relayFailNotice" class="call-fail" role="alert">
      <p class="call-fail__text">
        {{ relayFailNotice.before
        }}<a
          v-if="relayFailNotice.linkUrl"
          class="call-fail__link"
          :href="relayFailNotice.linkUrl"
          target="_blank"
          rel="noopener noreferrer"
        >{{ relayFailNotice.linkText }}</a>{{ relayFailNotice.after ?? '' }}
      </p>
      <button
        type="button"
        class="call-fail__close"
        :aria-label="t('call.closeNotice')"
        @click="relayFailNotice = null"
      >×</button>
    </div>
  </Teleport>
</template>

<style scoped>
.call-overlay {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--mc-overlay);
  backdrop-filter: var(--mc-blur);
  animation: mc-fade-in var(--mc-dur-base) var(--mc-ease-out);
}
.call-card {
  width: min(360px, calc(100vw - 32px));
  padding: 32px 24px 24px;
  border-radius: var(--mc-radius-xl);
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  text-align: center;
}
.call-card__icon {
  width: 64px;
  height: 64px;
  margin: 0 auto 12px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
  animation: mc-pop-in var(--mc-dur-slow) var(--mc-ease-spring);
}
.call-card__label { margin: 0; font-size: var(--mc-fs-sm); color: var(--td-text-color-secondary); }
.call-card__name { margin: 6px 0 24px; font-size: var(--mc-fs-title); color: var(--td-text-color-primary); }
.call-card__actions { display: flex; justify-content: center; gap: 24px; }
.call-float {
  position: fixed;
  z-index: 95;
  width: 320px;
  /* 手机小屏：宽度不超过视口，避免左右被裁 + 控制栏溢出 */
  max-width: calc(100vw - 8px);
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  border-radius: var(--mc-radius-lg);
  overflow: hidden;
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  animation: mc-fade-up var(--mc-dur-base) var(--mc-ease-out);
  min-width: 340px;
  min-height: 150px;
}
.call-float--video {
  min-width: 350px;
  min-height: 280px;
}
/* 顶部拖动条 */
.call-float__drag {
  height: 18px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: move;
  background: var(--td-bg-color-container);
  touch-action: none;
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
.call-float__videos {
  position: relative;
  width: 100%;
  flex: 1;
  min-height: 0;
  background: var(--mc-call-bg);
}
.call-float__voice {
  display: flex;
  flex: 1;
  min-height: 0;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding: 12px 16px;
  background: var(--td-bg-color-container);
}
.call-float__voice-label {
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
}
.call-float__remote { width: 100%; height: 100%; object-fit: cover; }
.call-float__local {
  position: absolute;
  right: 10px;
  bottom: 10px;
  width: 84px;
  height: 62px;
  border-radius: var(--mc-radius-sm);
  object-fit: cover;
  border: 1px solid var(--mc-hairline-strong);
}
/* 控制栏分两行：状态信息一行、操作按钮一行；两行都可换行，窄屏（手机）上
   不会因为按钮太多把「挂断」挤出浮窗可视区域（浮窗 overflow:hidden 会直接裁掉）。 */
.call-float__bar {
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 6px 10px 8px;
  min-width: 0;
}
.call-float__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  min-width: 0;
}
.call-float__actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  flex-wrap: wrap;
  gap: 2px 4px;
  min-width: 0;
}
.call-float__status {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
}
/* 连接路线标签（内网直连 / P2P / 服务器中转）：小圆角胶囊，颜色与状态文字区分开 */
.call-float__route {
  padding: 1px 8px;
  border-radius: var(--mc-radius-pill);
  font-size: 11px;
  line-height: 18px;
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
  white-space: nowrap;
}
/* 视频画质切换：小胶囊按钮 + 向上展开的档位列表 */
.call-float__quality { position: relative; flex-shrink: 0; }
.call-float__quality-btn {
  height: 22px;
  padding: 0 8px;
  border-radius: var(--mc-radius-pill);
  border: 1px solid var(--mc-hairline);
  background: transparent;
  color: var(--td-text-color-secondary);
  font-size: 11px;
  line-height: 1;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}
.call-float__quality-btn:hover {
  color: var(--td-text-color-primary);
  background: var(--td-bg-color-container-hover);
}
.call-float__quality-menu {
  position: absolute;
  right: 0;
  bottom: calc(100% + 6px);
  z-index: 6;
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 104px;
  padding: 4px;
  border-radius: var(--mc-radius-md);
  border: 1px solid var(--mc-hairline);
  background: var(--td-bg-color-container);
  box-shadow: var(--mc-shadow-2);
}
.call-float__quality-item {
  padding: 6px 8px;
  border: 0;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: var(--td-text-color-primary);
  font-size: var(--mc-fs-sm);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}
.call-float__quality-item:hover { background: var(--td-bg-color-container-hover); }
.call-float__quality-item.is-active {
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
}
.call-float__countdown {
  font-size: var(--mc-fs-sm);
  color: var(--td-warning-color);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.call-toast {
  position: fixed;
  left: 50%;
  bottom: 32px;
  z-index: 95;
  transform: translateX(-50%);
  padding: 10px 18px;
  border-radius: var(--mc-radius-pill);
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  color: var(--td-text-color-primary);
  font-size: var(--mc-fs-body);
  animation: mc-fade-up var(--mc-dur-base) var(--mc-ease-out);
}

/* 服务器中转重试 10 次仍失败的最终提示（挂断后保留，可关闭） */
.call-fail {
  position: fixed;
  left: 50%;
  bottom: 28px;
  z-index: 99;
  display: flex;
  align-items: flex-start;
  gap: 10px;
  width: min(560px, calc(100vw - 32px));
  transform: translateX(-50%);
  padding: 12px 14px;
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  border: 1px solid var(--td-error-color, #d54941);
  box-shadow: var(--mc-shadow-2);
  color: var(--td-text-color-primary);
  font-size: var(--mc-fs-sm);
  line-height: 1.6;
}
.call-fail__text { margin: 0; flex: 1; word-break: break-word; white-space: pre-wrap; }
.call-fail__link { color: var(--td-brand-color); text-decoration: underline; word-break: break-all; }
.call-fail__close {
  flex-shrink: 0;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--td-text-color-secondary);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
}
.call-fail__close:hover { background: var(--td-bg-color-container-hover, rgba(255, 255, 255, 0.08)); }
</style>

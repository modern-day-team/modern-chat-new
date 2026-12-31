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
import { computed, onBeforeUnmount, ref } from 'vue'
import {
  CallOffIcon, MicrophoneIcon, SoundMuteIcon,
} from '@/components/ui/icons'
import UiButton from '@/components/ui/UiButton.vue'
import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { http } from '@/core/network/http'
import { useAppI18n } from '@/composables/useAppI18n'
import type { ClientFrame, ServerFrame } from '@/types/proto'
import { classifyMediaError, classifyRoute, routeLabelKey, type IceServer } from './logic'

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

/** 通话状态：idle 未开始 / active 已加入 */
const active = ref(false)
const callId = ref('')
const convId = ref(0)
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
let quotaRemaining: number | null = null
let starting = false
// 群通话路线：每条 mesh 连接的路线（内网直连 / P2P / 服务器中转）；汇总后显示最差的一条
const routeByPeer = ref<Record<number, 'lan' | 'p2p' | 'relay'>>({})
let routeTimer: ReturnType<typeof setInterval> | null = null

const otherMembers = computed(() => members.value.filter((m) => m.userId !== props.selfId))
const memberCount = computed(() => members.value.length)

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
    } catch {
      // 单个连接取 stats 失败不影响其它成员
    }
  }
  routeByPeer.value = next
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

async function loadIceConfig() {
  if (iceServers.value.length) return
  try {
    const data = await http.get<{
      iceServers?: IceServer[]
      forceRelay?: boolean
      forceRelayUnavailable?: boolean
    }>('/call/config')
    iceServers.value = data.iceServers ?? []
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
    // 后端只在 TURN 凭据可用时才下发 forceRelay；被降级说明开了强制中继但 TURN 配不通。
    forceRelay.value = data.forceRelay === true
    if (data.forceRelayUnavailable) emit('error', t('call.relayUnavailable'))
  } catch {
    // 失败时退回空配置：只有 host candidates，同网可用
  }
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
  quotaRemaining = null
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
    await loadIceConfig()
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
    startGroupRoutePolling()
  } finally {
    starting = false
  }
}

async function loadQuota() {
  try {
    const data = await http.get<{ remainingSeconds: number; exempt: boolean }>('/call/quota')
    quotaRemaining = data.exempt ? null : data.remainingSeconds
  } catch {
    quotaRemaining = null
  }
}

function checkQuota() {
  if (quotaRemaining === null) return
  const left = quotaRemaining - elapsed.value
  if (left <= 0) {
    emit('error', t('call.quotaExhausted'))
    leave()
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
  <Teleport to="body">
    <!-- 群通话悬浮窗 -->
    <div v-if="active" class="call-float mc-elev-3" role="dialog" aria-modal="false" :aria-label="t('call.groupTitle')">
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
        <UiButton theme="danger" variant="text" shape="circle" size="small" :aria-label="t('call.groupLeave')" :title="t('call.groupLeave')" @click="leave">
          <template #icon><CallOffIcon size="18px" /></template>
        </UiButton>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.call-float {
  position: fixed;
  right: 24px;
  bottom: 24px;
  z-index: 900;
  padding: 14px;
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  min-width: 260px;
}

.call-float__voice {
  display: flex;
  flex-direction: column;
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

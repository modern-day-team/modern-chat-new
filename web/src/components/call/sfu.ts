/**
 * 视频通话的 SFU 客户端。
 *
 * 与点对点（CallOverlay）的差别：SDP 不再由两端互相交换，而是统一由 SFU 负责。
 * 流程：
 *   1. 客户端连上 SFU 的 WebSocket（wss://…/websocket）；
 *   2. SFU 主动下发 offer（event=offer），客户端 setRemoteDescription 后回 answer；
 *   3. 双向转发 ICE candidate（event=candidate）；
 *   4. SFU 把所有成员的音轨/视频轨混流后回传，客户端在 ontrack 里拿到远端媒体。
 *
 * 协议与语音通话服务器上的 sfu-ws 一致：{event, data}，data 是 JSON 字符串。
 */
import type { IceServer } from './logic'

/** SFU 下发的帧。 */
export interface SfuFrame {
  event: string
  data: string
}

/** SFU 会话句柄：封装 WebSocket 与 PeerConnection 的配对。 */
export interface SfuSession {
  /** 关闭连接并释放 PeerConnection。 */
  close(): void
  /** 底层 RTCPeerConnection（用于屏幕共享替换视频轨等）。 */
  rtc?: RTCPeerConnection
}

/**
 * 建立一条 SFU 会话。
 *
 * @param url        SFU 的 WebSocket 地址（wss://host/websocket）
 * @param stream     本地媒体流（音轨会被加入 PeerConnection）
 * @param onTrack    收到远端媒体时的回调
 * @param onState    连接状态变化（connecting / connected / failed），detail 为失败原因码（ws / ice / sdp / timeout）
 */
export async function connectSfu(
  url: string,
  stream: MediaStream,
  onTrack: (stream: MediaStream) => void,
  onState: (state: 'connecting' | 'connected' | 'failed', detail?: string) => void,
  options: { iceServers?: IceServer[]; forceRelay?: boolean; signal?: AbortSignal } = {},
): Promise<SfuSession> {
  if (typeof WebSocket === 'undefined') {
    throw new Error('当前浏览器不支持 WebSocket')
  }
  onState('connecting')
  if (typeof RTCPeerConnection === 'undefined') {
    throw new Error('当前浏览器不支持 WebRTC')
  }
  // 已取消（例如通话在建立期间被挂断）：直接退出，避免留下半开的连接。
  if (options.signal?.aborted) throw new DOMException('已取消', 'AbortError')
  const ws = new WebSocket(url)
  const pc = new RTCPeerConnection({
    iceServers: options.iceServers ?? [],
    ...(options.forceRelay ? { iceTransportPolicy: 'relay' as RTCIceTransportPolicy } : {}),
  })

  let closed = false
  const close = () => {
    if (closed) return
    closed = true
    try { ws.close() } catch { /* 忽略关闭异常 */ }
    try { pc.close() } catch { /* 忽略关闭异常 */ }
  }
  // 建立期间被取消：立即关掉 WebSocket 与 PeerConnection，并让等待方感知取消。
  const onAbort = () => {
    close()
  }
  options.signal?.addEventListener('abort', onAbort, { once: true })

  ws.onerror = () => {
    if (closed) return
    onState('failed', 'ws')
    close()
  }
  ws.onclose = () => {
    if (closed) return
    closed = true
    onState('failed', 'ws')
    try { pc.close() } catch { /* 忽略关闭异常 */ }
  }

  await new Promise<void>((resolve, reject) => {
    const onOpen = () => { cleanup(); resolve() }
    const onError = () => { cleanup(); reject(new Error('SFU 连接失败')) }
    const onAbort = () => { cleanup(); reject(new DOMException('已取消', 'AbortError')) }
    // WebSocket 握手超时：防火墙丢包时 open/error 都不会触发，超时后放弃等待并关闭连接。
    const timer = setTimeout(() => {
      cleanup()
      close()
      reject(new Error('SFU 连接超时'))
    }, 15_000)
    const cleanup = () => {
      clearTimeout(timer)
      ws.removeEventListener('open', onOpen)
      ws.removeEventListener('error', onError)
      options.signal?.removeEventListener('abort', onAbort)
    }
    ws.addEventListener('open', onOpen)
    ws.addEventListener('error', onError)
    options.signal?.addEventListener('abort', onAbort, { once: true })
  })

  for (const track of stream.getTracks()) {
    pc.addTrack(track, stream)
  }
  // 远端所有轨道统一收进同一个 MediaStream，并在所有 ontrack 回调里复用同一个对象。
  //
  // 不能每次 ontrack 都从 e.streams[0] 取流后直接赋给 <video>：
  // - SFU 下发的 SDP 若没带 msid（或各轨 msid 不同），浏览器会给每条轨各生成一个
  //   MediaStream，音轨/视频轨两次 ontrack 就会互相覆盖 srcObject，最后一次赋值只剩
  //   音轨 → 对端画面全黑（而本地预览正常）；
  // - 复用同一个 MediaStream 后，无论 SDP 怎么写，音视频都会同时挂在同一个 <video> 上。
  const remoteStream = new MediaStream()
  // 用 Set 记录已加入的轨：重协商期间同一轨可能重复触发 ontrack，
  // ended 监听器必须只在首次加入时注册一次，否则会无界累积。
  const seenTracks = new Set<string>()
  pc.ontrack = (e) => {
    const track = e.track
    if (track && !seenTracks.has(track.id)) {
      seenTracks.add(track.id)
      remoteStream.addTrack(track)
      track.addEventListener('ended', () => {
        seenTracks.delete(track.id)
        try { remoteStream.removeTrack(track) } catch { /* 已经移除 */ }
      })
    }
    applyLowLatencyReceiver(e.receiver)
    onTrack(remoteStream)
  }
  pc.onicecandidate = (e) => {
    if (e.candidate && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ event: 'candidate', data: JSON.stringify(e.candidate) }))
    }
  }
  pc.onconnectionstatechange = () => {
    const st = pc.connectionState
    if (st === 'connected') onState('connected')
    else if (st === 'failed') {
      onState('failed', 'ice')
      close()
    }
  }

  ws.onmessage = async (evt) => {
    let msg: SfuFrame
    try {
      msg = JSON.parse(String(evt.data)) as SfuFrame
    } catch {
      return
    }
    if (!msg || !msg.event) return
    if (msg.event === 'offer') {
      try {
        const offer = JSON.parse(msg.data) as RTCSessionDescriptionInit
        await pc.setRemoteDescription(offer)
        const answer = await pc.createAnswer()
        await pc.setLocalDescription(answer)
        ws.send(JSON.stringify({ event: 'answer', data: JSON.stringify(answer) }))
      } catch {
        onState('failed', 'sdp')
        close()
      }
    } else if (msg.event === 'candidate') {
      try {
        const cand = JSON.parse(msg.data) as RTCIceCandidateInit
        await pc.addIceCandidate(cand)
      } catch {
        // 过期 candidate：丢弃即可，不影响已建立的连接
      }
    }
  }

  return { close, rtc: pc }
}

/**
 * 降低远端媒体的播放缓冲：Chromium 的 jitterBufferTarget / playoutDelayHint 默认会给
 * 视频留几十到几百毫秒抖动缓冲，弱网重传时还会继续增大，表现为「画面慢半拍 / 卡一阵才更新」。
 * 实时通话里把目标延迟压到最小，丢包交给 NACK 重传补，不再靠加大缓冲掩盖。
 */
export function applyLowLatencyReceiver(receiver: RTCRtpReceiver | null | undefined): void {
  if (!receiver) return
  // 两个属性在部分浏览器 / TS lib.dom 版本里不存在或是只读，用 Reflect.set 写入并忽略失败，
  // 不做类型断言（避免 as unknown as 这类绕过类型检查的写法）。
  try {
    Reflect.set(receiver, 'jitterBufferTarget', 0)
  } catch {
    /* 浏览器不支持/只读：忽略 */
  }
  try {
    Reflect.set(receiver, 'playoutDelayHint', 0)
  } catch {
    /* 已废弃的 Chromium 属性：忽略 */
  }
}

/**
 * 把房间令牌拼到 SFU 地址上（保留原有查询参数）。
 *
 * 令牌由主服务器为本次通话签发并绑定 callId，SFU 服务端据此校验并按房间隔离媒体；
 * 没有令牌或令牌无效的连接会被 SFU 拒绝。
 */
export function sfuRoomUrl(baseUrl: string, token: string): string {
  const base = baseUrl.trim()
  if (!base || !token) return base
  return `${base}${base.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`
}

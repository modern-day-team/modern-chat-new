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
}

/**
 * 建立一条 SFU 会话。
 *
 * @param url        SFU 的 WebSocket 地址（wss://host/websocket）
 * @param stream     本地媒体流（音轨会被加入 PeerConnection）
 * @param onTrack    收到远端媒体时的回调
 * @param onState    连接状态变化（connecting / connected / failed），用于界面提示
 */
export async function connectSfu(
  url: string,
  stream: MediaStream,
  onTrack: (stream: MediaStream) => void,
  onState: (state: 'connecting' | 'connected' | 'failed', detail?: string) => void,
  options: { iceServers?: IceServer[]; forceRelay?: boolean } = {},
): Promise<SfuSession> {
  if (typeof WebSocket === 'undefined') {
    throw new Error('当前浏览器不支持 WebSocket')
  }
  onState('connecting')
  if (typeof RTCPeerConnection === 'undefined') {
    throw new Error('当前浏览器不支持 WebRTC')
  }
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

  ws.onerror = () => {
    if (closed) return
    onState('failed', 'websocket 错误')
    close()
  }
  ws.onclose = () => {
    if (closed) return
    closed = true
    onState('failed', 'websocket 已断开')
    try { pc.close() } catch { /* 忽略关闭异常 */ }
  }

  await new Promise<void>((resolve, reject) => {
    const onOpen = () => { cleanup(); resolve() }
    const onError = () => { cleanup(); reject(new Error('SFU 连接失败')) }
    const cleanup = () => {
      ws.removeEventListener('open', onOpen)
      ws.removeEventListener('error', onError)
    }
    ws.addEventListener('open', onOpen)
    ws.addEventListener('error', onError)
  })

  for (const track of stream.getTracks()) {
    pc.addTrack(track, stream)
  }
  pc.ontrack = (e) => {
    const s = e.streams[0] ?? new MediaStream([e.track])
    onTrack(s)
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
      onState('failed', '媒体连接失败')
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
        onState('failed', 'SDP 协商失败')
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

  return { close }
}

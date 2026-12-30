// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WsChannel } from './ws'

/**
 * 回归：重连退避必须带 full jitter。固定 1s→2s→4s 的退避会让发布重启 / 网络恢复时
 * 同时断开的所有客户端按同一节拍重连，形成惊群；jitter 把等待打散到 [0, delay]。
 */

interface Options {
  url: () => string
  canConnect: () => boolean
  onOpen: () => void
  onClose: (info: { opened: boolean; userClosed: boolean }) => void
  onFrame: () => void
  onHandshakeFailThreshold: () => void
  handshakeFailLimit?: number
}

/** 可触发 open/close 的最小 WebSocket 替身；close() 立即回调 onclose。 */
class FakeSocket {
  static OPEN = 1
  static instances: FakeSocket[] = []
  readyState = 1
  onopen: (() => void) | null = null
  onclose: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onerror: (() => void) | null = null

  constructor(public url: string) {
    FakeSocket.instances.push(this)
  }

  send(): void {}
  close(): void {
    this.readyState = 3
    this.onclose?.()
  }
}

function makeChannel(over: Partial<Options> = {}): WsChannel {
  return new WsChannel({
    url: () => 'ws://localhost/ws',
    canConnect: () => true,
    onOpen: () => {},
    onClose: () => {},
    onFrame: () => {},
    onHandshakeFailThreshold: () => {},
    ...over,
  })
}

beforeEach(() => {
  vi.useFakeTimers()
  FakeSocket.instances = []
  vi.stubGlobal('WebSocket', FakeSocket)
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('WsChannel 重连 full jitter', () => {
  it('首次重连等待落在 [0, 1000ms) 而非固定 1000ms', () => {
    vi.spyOn(Math, 'random').mockReturnValue(0.25)
    const channel = makeChannel()
    channel.connect()
    // 让连接建立过，onclose 才按「已建立后断开」计、不触发握手探测
    FakeSocket.instances[0]!.onopen?.()
    FakeSocket.instances[0]!.close()

    // Math.random()=0.25 → 等待 250ms；固定退避实现会在 1000ms 时才排定
    vi.advanceTimersByTime(249)
    expect(FakeSocket.instances).toHaveLength(1)
    vi.advanceTimersByTime(1)
    expect(FakeSocket.instances).toHaveLength(2)
  })

  it('握手连续失败时退避上界翻倍，每次仍乘一个 jitter 因子', () => {
    const rand = vi.spyOn(Math, 'random').mockReturnValue(0.5)
    const channel = makeChannel({
      onHandshakeFailThreshold: () => {},
      handshakeFailLimit: 10, // 避免达到阈值后 resetHandshakeFails 干扰本用例
    })
    channel.connect()
    // 不触发 onopen：模拟服务端不可达，连接建立前就断开
    FakeSocket.instances[0]!.close()

    // 第一次：1000 * 0.5 = 500ms
    vi.advanceTimersByTime(500)
    expect(FakeSocket.instances).toHaveLength(2)
    // 第二次：reconnectDelay 已翻倍为 2000，jitter 后 1000ms
    FakeSocket.instances[1]!.close()
    vi.advanceTimersByTime(999)
    expect(FakeSocket.instances).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(FakeSocket.instances).toHaveLength(3)
    expect(rand).toHaveBeenCalled()
  })

  it('用户主动断开不排定重连', () => {
    const channel = makeChannel()
    channel.connect()
    FakeSocket.instances[0]!.onopen?.()
    channel.disconnect()
    vi.advanceTimersByTime(60_000)
    expect(FakeSocket.instances).toHaveLength(1)
  })

  it('visibilitychange 监听随连接生命周期挂载与摘除，不随重建通道累积', () => {
    const addSpy = vi.spyOn(document, 'addEventListener')
    const removeSpy = vi.spyOn(document, 'removeEventListener')
    const channel = makeChannel()
    channel.connect()
    expect(addSpy.mock.calls.some(([type]) => type === 'visibilitychange')).toBe(true)

    FakeSocket.instances[0]!.onopen?.()
    channel.disconnect()
    expect(removeSpy.mock.calls.some(([type]) => type === 'visibilitychange')).toBe(true)
  })
})

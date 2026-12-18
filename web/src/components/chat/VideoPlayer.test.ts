// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createApp, h, nextTick, reactive } from 'vue'
import { MB_BYTES } from '@/config/videoPreference'

vi.mock('@/composables/useAppI18n', () => ({ useAppI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/i18n', () => ({ currentLang: () => 'zh-CN', setLang: vi.fn() }))

import VideoPlayer from './VideoPlayer.vue'
import { usePrefsStore } from '@/stores/prefs'

describe('视频延迟加载与自动加载', () => {
  const root = document.createElement('div')
  document.body.appendChild(root)
  let app: ReturnType<typeof createApp> | undefined
  const play = vi.fn(async () => {})
  const fetchMedia = vi.fn()
  let frames: FrameRequestCallback[] = []
  let pinia: ReturnType<typeof createPinia>

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    localStorage.clear()
    frames = []
    fetchMedia.mockReset()
    play.mockClear()
    vi.stubGlobal('fetch', fetchMedia)
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      frames.push(cb)
      return frames.length
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'play', { configurable: true, value: play })
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  async function flushPromises() {
    for (let n = 0; n < 6; n++) await Promise.resolve()
    await nextTick()
  }

  async function mountVideo(settings = { enabled: true, maxMB: 15 }, extra = {}) {
    usePrefsStore().setVideoAutoLoad(settings)
    const props = reactive({ src: '/uploads/video.mp4', sourceUrl: '/uploads/video.mp4', autoLoadBytes: 4 * MB_BYTES, ...extra })
    const instance = createApp({ render: () => h(VideoPlayer, props) })
    app = instance
    instance.use(pinia)
    instance.config.warnHandler = (message) => { throw new Error(message) }
    instance.mount(root)
    await nextTick()
    return {
      get video() {
        return root.querySelector('video')!
      },
      get src() {
        return this.video.getAttribute('src')
      },
      get preload() {
        return this.video.getAttribute('preload')
      },
      get cover() {
        return root.querySelector('.mc-video__cover')
      },
      props,
      unmount: () => instance.unmount(),
    }
  }

  it('关闭时不绑定 src，不请求或播放，点击才加载并播放', async () => {
    const w = await mountVideo({ enabled: false, maxMB: 1024 })
    expect(w.src).toBeNull()
    expect(fetchMedia).not.toHaveBeenCalled()
    w.cover!.dispatchEvent(new Event('click', { bubbles: true }))
    await nextTick()
    // 容器和封面各处理一次 click；手动开始播放，但不能重复激活或请求。
    expect(w.src).toBe('/uploads/video.mp4')
    for (const cb of frames) cb(1)
    expect(play).toHaveBeenCalledTimes(1)
    expect(fetchMedia).not.toHaveBeenCalled()
    w.unmount()
  })

  it('开启后对已知大小合格的视频预加载，但不播放', async () => {
    const w = await mountVideo()
    await flushPromises()
    expect(w.src).toBe('/uploads/video.mp4')
    expect(w.preload).toBe('auto')
    for (const cb of frames) cb(1)
    expect(fetchMedia).not.toHaveBeenCalled()
    expect(play).not.toHaveBeenCalled()
    w.unmount()
  })

  it.each([
    [15 * MB_BYTES, true],
    [15 * MB_BYTES + 1, false],
  ])('阈值边界 %d 字节', async (bytes, ok) => {
    const w = await mountVideo(undefined, { autoLoadBytes: bytes })
    await nextTick()
    expect(w.src).toBe(ok ? '/uploads/video.mp4' : null)
    w.unmount()
  })

  it('未知大小时仅用 HEAD 确认大小，符合后加载；不播放', async () => {
    fetchMedia.mockResolvedValueOnce(new Response(null, { status: 200, headers: { 'content-length': '4096' } }))
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await flushPromises()
    expect(fetchMedia).toHaveBeenCalledWith('/uploads/video.mp4', expect.objectContaining({ method: 'HEAD' }))
    expect(w.src).toBe('/uploads/video.mp4')
    expect(play).not.toHaveBeenCalled()
    w.unmount()
  })

  it.each([
    ['超阈值', new Response(null, { status: 200, headers: { 'content-length': String(16 * MB_BYTES) } })],
    ['未声明长度', new Response(null, { status: 200 })],
    ['HEAD 不支持', new Response(null, { status: 405, headers: { 'content-length': '4096' } })],
    ['大小不合法', new Response(null, { status: 200, headers: { 'content-length': '0' } })],
  ])('HEAD 结果不可自动加载：%s；保留手动入口', async (_, response) => {
    fetchMedia.mockResolvedValueOnce(response)
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await flushPromises()
    expect(w.src).toBeNull()
    expect(w.cover).not.toBeNull()
    w.unmount()
  })

  it('HEAD 失败/超时可以回退手动，之后成功检查可触发加载', async () => {
    vi.useFakeTimers()
    fetchMedia.mockImplementationOnce((_url: string, init: RequestInit) =>
      new Promise((_, reject) => {
        init.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
      }),
    )
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await vi.advanceTimersByTimeAsync(10_000)
    expect(w.src).toBeNull()
    const prefs = usePrefsStore()
    fetchMedia.mockResolvedValueOnce(new Response(null, { status: 200, headers: { 'content-length': '4096' } }))
    prefs.setVideoAutoLoad({ enabled: false })
    await nextTick()
    prefs.setVideoAutoLoad({ enabled: true })
    await vi.advanceTimersByTimeAsync(1)
    await nextTick()
    expect(w.src).toBe('/uploads/video.mp4')
    w.unmount()
  })

  it('调整上限只加载尚未加载的合格视频，不卸载已加载视频，也不自动出声', async () => {
    const w = await mountVideo({ enabled: true, maxMB: 8 }, { autoLoadBytes: 12 * MB_BYTES })
    await nextTick()
    expect(w.src).toBeNull()
    const prefs = usePrefsStore()
    prefs.setVideoAutoLoad({ maxMB: 20 })
    await flushPromises()
    expect(w.src).toBe('/uploads/video.mp4')
    prefs.setVideoAutoLoad({ maxMB: 1 })
    await nextTick()
    expect(w.src).toBe('/uploads/video.mp4')
    expect(play).not.toHaveBeenCalled()
    w.unmount()
  })

  it('关闭自动加载后保留手动播放器的已有激活状态；关闭期间不加载新视频', async () => {
    const w = await mountVideo({ enabled: true, maxMB: 10 }, { autoLoadBytes: 12 * MB_BYTES })
    await nextTick()
    expect(w.src).toBeNull()
    w.props.autoLoadBytes = 4 * MB_BYTES
    await flushPromises()
    expect(w.src).toBe('/uploads/video.mp4')
    usePrefsStore().setVideoAutoLoad({ enabled: false })
    await nextTick()
    expect(w.src).toBe('/uploads/video.mp4')
    w.unmount()
  })

  it('后台不触发 HEAD，恢复可见后继续加载', async () => {
    let mode = 'hidden'
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => mode })
    fetchMedia.mockResolvedValueOnce(new Response(null, { status: 200, headers: { 'content-length': '4096' } }))
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await flushPromises()
    expect(fetchMedia).not.toHaveBeenCalled()
    mode = 'visible'
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(w.src).toBe('/uploads/video.mp4')
    w.unmount()
  })
})

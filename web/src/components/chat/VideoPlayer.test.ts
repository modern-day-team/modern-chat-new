// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createApp, h, nextTick, reactive } from 'vue'
import { MB_BYTES } from '@/config/videoPreference'

vi.mock('@/composables/useAppI18n', () => ({ useAppI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/i18n', () => ({ currentLang: () => 'zh-CN', setLang: vi.fn() }))
const metaMedia = vi.hoisted(() => vi.fn())
vi.mock('@/api', () => ({ uploadApi: { meta: metaMedia } }))

import VideoPlayer from './VideoPlayer.vue'
import { usePrefsStore } from '@/stores/prefs'

describe('视频延迟加载与自动加载', () => {
  // 每次挂载使用独立容器：并发挂载用例互不覆盖 DOM，也不会触发
  // 「同一容器重复 mount」的 Vue 告警或卸载 A 误清 B 的容器标记。
  let unmountAll: Array<() => void> = []
  let hosts: HTMLElement[] = []
  const play = vi.fn(async () => {})
  const fetchMedia = vi.fn()
  const blobUrls = new Set<string>()
  let frames: FrameRequestCallback[] = []
  let pinia: ReturnType<typeof createPinia>

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    localStorage.clear()
    frames = []
    fetchMedia.mockReset()
    metaMedia.mockReset()
    blobUrls.clear()
    play.mockClear()
    vi.stubGlobal('fetch', fetchMedia)
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => {
      const url = `blob:modernchat-${blobUrls.size}`
      blobUrls.add(url)
      return url
    })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation((url) => {
      blobUrls.delete(url)
    })
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      frames.push(cb)
      return frames.length
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'play', { configurable: true, value: play })
    Object.defineProperty(HTMLMediaElement.prototype, 'load', { configurable: true, value: vi.fn() })
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
  })

  afterEach(() => {
    for (let i = unmountAll.length - 1; i >= 0; i--) unmountAll[i]!()
    for (const host of hosts) host.remove()
    unmountAll = []
    hosts = []
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  async function flushPromises() {
    await Promise.resolve()
    await nextTick()
    for (let n = 0; n < 6; n++) {
      await new Promise((resolve) => setTimeout(resolve, 0))
      await nextTick()
    }
    await nextTick()
  }

  async function mountVideo(settings = { enabled: true, maxMB: 15 }, extra = {}) {
    usePrefsStore().setVideoAutoLoad(settings)
    const props = reactive({ src: '/uploads/video.mp4', sourceUrl: '/uploads/video.mp4', autoLoadBytes: 4 * MB_BYTES, ...extra })
    let nativeVideo: HTMLVideoElement | null = null
    const host = document.createElement('div')
    document.body.appendChild(host)
    hosts.push(host)
    const instance = createApp({
      render: () => h(VideoPlayer, { ...props, ref: (value: unknown) => {
        nativeVideo = (value as { $?: { setupState?: { videoEl?: HTMLVideoElement } } } | null)?.$?.setupState?.videoEl ?? null
      } }),
    })
    instance.use(pinia)
    instance.config.warnHandler = (message) => { throw new Error(message) }
    instance.mount(host)
    await nextTick()
    let unmounted = false
    const unmount = () => {
      if (unmounted) return
      unmounted = true
      instance.unmount()
      host.remove()
    }
    unmountAll.push(unmount)
    return {
      get video() {
        return host.querySelector('video')!
      },
      get src() {
        return this.video.getAttribute('src')
      },
      get preload() {
        return this.video.getAttribute('preload')
      },
      get cover() {
        return host.querySelector('.mc-video__cover')
      },
      get element() {
        if (!nativeVideo) throw new Error(`missing mounted video element: ${host.innerHTML}`)
        return nativeVideo!
      },
      props,
      unmount,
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

  it('上传缓存从远端地址换成 Blob 时保留自动加载结果和播放状态，不重新发 HEAD', async () => {
    fetchMedia.mockResolvedValueOnce(new Response(null, { status: 200, headers: { 'content-length': '4096' } }))
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await flushPromises()
    expect(w.src).toBe('/uploads/video.mp4')
    w.props.src = URL.createObjectURL(new Blob(['local video']))
    await flushPromises()
    expect(w.element.getAttribute('src')).toBe('blob:modernchat-0')
    expect(w.preload).toBe('auto')
    expect(fetchMedia).toHaveBeenCalledTimes(1)
    w.props.autoLoadBytes = 12 * MB_BYTES
    await flushPromises()
    expect(w.element.getAttribute('src')).toBe('blob:modernchat-0')
    expect(fetchMedia).toHaveBeenCalledTimes(1)
    w.unmount()
    fetchMedia.mockClear()
    play.mockClear()
    frames = []

    const remote = await mountVideo(undefined, { autoLoadBytes: 16 * MB_BYTES })
    await flushPromises()
    expect(remote.cover).not.toBeNull()
    remote.cover!.dispatchEvent(new Event('click', { bubbles: true }))
    for (const cb of frames) cb(1)
    const beforeBlobSwitch = frames.length
    remote.props.src = URL.createObjectURL(new Blob(['clicked video']))
    await flushPromises()
    expect(remote.video.getAttribute('src')).toBe('blob:modernchat-1')
    expect(remote.preload).toBe('auto')
    expect(fetchMedia).not.toHaveBeenCalled()
    expect(play).toHaveBeenCalledTimes(1)
    for (const cb of frames.slice(beforeBlobSwitch)) cb(1)
    expect(play).toHaveBeenCalledTimes(1)
    remote.unmount()
  })

  it('远端 HEAD 期间切换至本地 Blob，取消旧检查且不重复加载本地视频', async () => {
    const pending: AbortSignal[] = []
    fetchMedia.mockImplementationOnce((_url: string, init: RequestInit) => {
      if (init.signal) pending.push(init.signal)
      return new Promise(() => {})
    })
    const w = await mountVideo(undefined, { autoLoadBytes: undefined })
    await flushPromises()
    w.props.src = URL.createObjectURL(new Blob(['local video']))
    await flushPromises()
    expect(w.element.getAttribute('src')).toBe('blob:modernchat-0')
    expect(pending[0]!.aborted).toBe(true)
    expect(fetchMedia).toHaveBeenCalledTimes(1)
    w.props.src = '/uploads/new-release.mp4'
    await flushPromises()
    expect(fetchMedia).toHaveBeenCalledTimes(2)
    w.unmount()
  })

  it('跨域对象存储的 HEAD 被 CORS 挡住时，改用同源后端代查大小并自动加载', async () => {
    metaMedia.mockResolvedValueOnce({ size: 4 * MB_BYTES })
    const w = await mountVideo(undefined, {
      sourceUrl: 'https://cdn.example.com/2026/12/a.mp4',
      autoLoadBytes: undefined,
    })
    await flushPromises()
    expect(metaMedia).toHaveBeenCalledWith('https://cdn.example.com/2026/12/a.mp4', expect.any(AbortSignal))
    expect(w.src).toBe('/uploads/video.mp4')
    expect(play).not.toHaveBeenCalled()
    w.unmount()
  })

  it('跨域对象存储经后端代查超过阈值时不加载，失败也保留手动入口', async () => {
    metaMedia.mockResolvedValueOnce({ size: (15 * MB_BYTES) + 1 })
    const tooBig = await mountVideo(undefined, {
      sourceUrl: 'https://cdn.example.com/2026/12/big.mp4',
      autoLoadBytes: undefined,
    })
    await flushPromises()
    expect(tooBig.src).toBeNull()
    tooBig.unmount()

    metaMedia.mockRejectedValueOnce(new Error('network'))
    const offline = await mountVideo(undefined, {
      sourceUrl: 'https://cdn.example.com/2026/12/big.mp4',
      autoLoadBytes: undefined,
    })
    await flushPromises()
    expect(offline.src).toBeNull()
    expect(offline.cover).not.toBeNull()
    offline.unmount()
  })

  it('协议相对 URL 与页面同源才直连 HEAD；外部域名走后端', async () => {
    metaMedia.mockResolvedValueOnce({ size: 4 * MB_BYTES })
    fetchMedia.mockResolvedValueOnce(new Response(null, { status: 200, headers: { 'content-length': '4096' } }))
    const local = await mountVideo(undefined, { sourceUrl: '/uploads/local.mp4', autoLoadBytes: undefined })
    await flushPromises()
    expect(fetchMedia).toHaveBeenCalledTimes(1)
    expect(metaMedia).not.toHaveBeenCalled()
    expect(local.src).toBe('/uploads/video.mp4')
    local.unmount()

    const http = await mountVideo(undefined, {
      sourceUrl: '//cdn.example.com/2026/12/a.mp4',
      autoLoadBytes: undefined,
    })
    await flushPromises()
    expect(metaMedia).toHaveBeenCalledWith('//cdn.example.com/2026/12/a.mp4', expect.any(AbortSignal))
    expect(http.src).toBe('/uploads/video.mp4')
    http.unmount()
  })

  it('大视频从远端换成 Blob 别名仍必须遵守阈值，不能绕过', async () => {
    const w = await mountVideo({ enabled: true, maxMB: 10 }, { autoLoadBytes: 12 * MB_BYTES })
    await flushPromises()
    expect(w.src).toBeNull()
    w.props.src = URL.createObjectURL(new Blob(['large local video']))
    await flushPromises()
    expect(w.video.getAttribute('src')).toBeNull()
    w.unmount()
  })

  it('卸载取消正在等待名额的检查，不留下网络请求或击中下一个组件', async () => {
    const signals: AbortSignal[] = []
    const targets: string[] = []
    metaMedia.mockImplementation((_target: string, signal: AbortSignal) => new Promise((resolve) => {
      targets.push(_target)
      signals.push(signal)
      signal?.addEventListener('abort', () => resolve({ size: 0 }), { once: true })
    }))
    const first = await mountVideo(undefined, { sourceUrl: 'https://cdn.example.com/0.mp4', autoLoadBytes: undefined })
    const second = await mountVideo(undefined, { sourceUrl: 'https://cdn.example.com/1.mp4', autoLoadBytes: undefined })
    // 并发上限为 2：third 只能排队，不会立即发请求。
    const third = await mountVideo(undefined, { sourceUrl: 'https://cdn.example.com/2.mp4', autoLoadBytes: undefined })
    await flushPromises()
    expect(metaMedia).toHaveBeenCalledTimes(2)
    expect(targets).toEqual(['https://cdn.example.com/0.mp4', 'https://cdn.example.com/1.mp4'])

    // 排队中卸载 third：释放后不应补发 third 的请求，也不应挤占其他组件。
    third.unmount()
    first.unmount()
    expect(signals[0]?.aborted).toBe(true)
    await flushPromises()
    await flushPromises()
    expect(targets).toEqual(['https://cdn.example.com/0.mp4', 'https://cdn.example.com/1.mp4'])
    expect(signals[1]?.aborted).toBe(false)

    // 空出的名额可正常给后续挂载的组件使用。
    const later = await mountVideo(undefined, { sourceUrl: 'https://cdn.example.com/3.mp4', autoLoadBytes: undefined })
    await flushPromises()
    expect(targets).toEqual([
      'https://cdn.example.com/0.mp4',
      'https://cdn.example.com/1.mp4',
      'https://cdn.example.com/3.mp4',
    ])
    second.unmount()
    later.unmount()
    expect(signals[1]?.aborted).toBe(true)
    expect(signals[2]?.aborted).toBe(true)
  })
  it('音量滑杆调节播放器音量，拖到 0 静音，拖离 0 取消静音', async () => {
    const w = await mountVideo({ enabled: false, maxMB: 1024 })
    w.cover!.dispatchEvent(new Event('click', { bubbles: true }))
    await nextTick()
    const video = w.video
    expect(video.volume).toBe(1)

    const range = document.querySelector<HTMLInputElement>('.mc-video__volume-range')
    expect(range).not.toBeNull()
    range!.value = '35'
    range!.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(video.volume).toBeCloseTo(0.35, 5)
    expect(video.muted).toBe(false)
    expect(document.querySelector('.mc-video__volume-value')!.textContent).toBe('35')

    range!.value = '0'
    range!.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(video.muted).toBe(true)

    range!.value = '80'
    range!.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    expect(video.muted).toBe(false)
    expect(video.volume).toBeCloseTo(0.8, 5)
    w.unmount()
  })

  it('音量设置在媒体就绪后同步到 video 元素', async () => {
    const w = await mountVideo({ enabled: false, maxMB: 1024 })
    w.cover!.dispatchEvent(new Event('click', { bubbles: true }))
    await nextTick()
    const range = document.querySelector<HTMLInputElement>('.mc-video__volume-range')!
    range.value = '60'
    range.dispatchEvent(new Event('input', { bubbles: true }))
    await nextTick()
    const video = w.video
    video.volume = 1
    video.dispatchEvent(new Event('loadedmetadata'))
    expect(video.volume).toBeCloseTo(0.6, 5)
    expect(video.muted).toBe(false)
    w.unmount()
  })

})

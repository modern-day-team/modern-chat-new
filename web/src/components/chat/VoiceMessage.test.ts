// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick } from 'vue'

vi.mock('@/composables/useAppI18n', () => ({ useAppI18n: () => ({ t: (key: string) => key }) }))

import VoiceMessage from './VoiceMessage.vue'
import { WAVEFORM_BARS, readCachedWaveform, writeCachedWaveform } from './voiceWaveform'

describe('语音气泡：波形与拖动进度', () => {
  const root = document.createElement('div')
  document.body.appendChild(root)
  let app: ReturnType<typeof createApp> | undefined
  const play = vi.fn(async () => {})
  const pause = vi.fn()
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    localStorage.clear()
    play.mockClear()
    pause.mockClear()
    fetchMock = vi.fn(async () => ({
      ok: true,
      arrayBuffer: async () => new ArrayBuffer(8),
    }))
    vi.stubGlobal('fetch', fetchMock)
    class FakeAudioContext {
      async decodeAudioData() {
        return { numberOfChannels: 1, getChannelData: () => new Float32Array([0, 1, 0, 0.5, 0, 0.8]) }
      }
      close() {}
    }
    vi.stubGlobal('AudioContext', FakeAudioContext)
    Object.defineProperty(HTMLMediaElement.prototype, 'play', { configurable: true, value: play })
    Object.defineProperty(HTMLMediaElement.prototype, 'pause', { configurable: true, value: pause })
    Object.defineProperty(HTMLMediaElement.prototype, 'load', { configurable: true, value: vi.fn() })
    // happy-dom 默认不实现媒体属性，给 currentTime/duration/readyState 补可控实现
    let currentTimeValue = 0
    Object.defineProperty(HTMLMediaElement.prototype, 'currentTime', {
      configurable: true,
      get: () => currentTimeValue,
      set: (v: number) => {
        currentTimeValue = v
      },
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'duration', {
      configurable: true,
      get: () => 10,
    })
    Object.defineProperty(HTMLMediaElement.prototype, 'readyState', {
      configurable: true,
      get: () => 2,
    })
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    root.replaceChildren()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    localStorage.clear()
    delete (window as unknown as Record<string, unknown>)['mc-playing-voice']
  })

  async function flush() {
    await nextTick()
    await Promise.resolve()
    await nextTick()
  }

  it('挂载后渲染 24 根等高占位柱，未点击前不发波形请求', async () => {
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/voice.webm' }) })
    app.mount(root)
    await flush()

    const bars = root.querySelectorAll('.mc-voice__bar')
    expect(bars).toHaveLength(WAVEFORM_BARS)
    expect(fetchMock).not.toHaveBeenCalled()
    expect(root.querySelector('[role="slider"]')?.getAttribute('aria-valuemin')).toBe('0')
  })

  it('点击播放后才按需加载波形并写入缓存，播放中再次点击暂停', async () => {
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/voice.webm' }) })
    app.mount(root)
    await flush()

    root.querySelector<HTMLButtonElement>('.mc-voice__btn')?.click()
    await flush()
    await new Promise((r) => setTimeout(r, 0))
    await flush()

    expect(play).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith('/uploads/voice.webm', { credentials: 'same-origin' })
    expect(readCachedWaveform('/uploads/voice.webm')).not.toBeNull()
    const heights = [...root.querySelectorAll<HTMLElement>('.mc-voice__bar')].map((el) => el.style.height)
    expect(new Set(heights).size).toBeGreaterThan(1)

    const audio = root.querySelector<HTMLAudioElement>('audio')!
    audio.dispatchEvent(new Event('play'))
    await flush()
    root.querySelector<HTMLButtonElement>('.mc-voice__btn')?.click()
    await flush()
    expect(pause).toHaveBeenCalled()
  })

  it('已有缓存波形时首屏直接展示真实柱高，不重复请求', async () => {
    writeCachedWaveform('/uploads/cached.webm', [100, 0, 100, 0])
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/cached.webm' }) })
    app.mount(root)
    await flush()

    const heights = [...root.querySelectorAll<HTMLElement>('.mc-voice__bar')].map((el) => el.style.height)
    expect(heights).toContain('100%')
    expect(heights).toContain('12%')
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('波形区点击/拖动会 seek，拖动时暂停、松手按原播放态续播', async () => {
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/drag.webm' }) })
    app.mount(root)
    await flush()

    const wave = root.querySelector<HTMLElement>('.mc-voice__wave')!
    const audio = root.querySelector<HTMLAudioElement>('audio')!
    wave.getBoundingClientRect = () =>
      ({ left: 100, width: 200, top: 0, height: 28, right: 300, bottom: 28, x: 100, y: 0, toJSON: () => ({}) }) as DOMRect

    // 先拿到时长并播起来
    audio.dispatchEvent(new Event('loadedmetadata'))
    await flush()
    root.querySelector<HTMLButtonElement>('.mc-voice__btn')?.click()
    await flush()
    audio.dispatchEvent(new Event('play'))
    await flush()
    expect(play).toHaveBeenCalledTimes(1)

    wave.dispatchEvent(new PointerEvent('pointerdown', { clientX: 150, pointerId: 1, bubbles: true }))
    await flush()
    expect(pause).toHaveBeenCalled()
    wave.dispatchEvent(new PointerEvent('pointermove', { clientX: 250, pointerId: 1, bubbles: true }))
    wave.dispatchEvent(new PointerEvent('pointerup', { clientX: 250, pointerId: 1, bubbles: true }))
    await flush()
    await new Promise((r) => setTimeout(r, 0))
    await flush()

    // 250 → (250-100)/200 = 0.75 → 7.5s
    expect(audio.currentTime).toBeCloseTo(7.5, 3)
    // 原本在播，松手后恢复播放
    expect(play).toHaveBeenCalledTimes(2)
  })

  it('键盘左右键 ±1s、Home/End 定位首尾', async () => {
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/key.webm' }) })
    app.mount(root)
    await flush()

    const audio = root.querySelector<HTMLAudioElement>('audio')!
    audio.dispatchEvent(new Event('loadedmetadata'))
    await flush()
    const wave = root.querySelector<HTMLElement>('.mc-voice__wave')!

    wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    await flush()
    expect(audio.currentTime).toBeCloseTo(1, 3)

    wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    await flush()
    expect(audio.currentTime).toBeCloseTo(2, 3)

    wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    await flush()
    expect(audio.currentTime).toBeCloseTo(1, 3)

    wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    await flush()
    expect(audio.currentTime).toBeCloseTo(10, 3)

    wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    await flush()
    expect(audio.currentTime).toBeCloseTo(0, 3)
  })

  it('全局播放权：另一条语音抢占后本条暂停', async () => {
    app = createApp({ render: () => h(VoiceMessage, { src: '/uploads/a.webm' }) })
    app.mount(root)
    await flush()

    const audio = root.querySelector<HTMLAudioElement>('audio')!
    root.querySelector<HTMLButtonElement>('.mc-voice__btn')?.click()
    await flush()
    audio.dispatchEvent(new Event('play'))
    await flush()

    // 模拟另一条语音抢走全局播放权
    ;(window as unknown as Record<string, string>)['mc-playing-voice'] = 'other-voice'
    audio.dispatchEvent(new Event('timeupdate'))
    await flush()
    expect(pause).toHaveBeenCalled()
  })
})

// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const captureVideoPoster = vi.hoisted(() => vi.fn())
vi.mock('@/composables/videoPoster', () => ({ captureVideoPoster }))
vi.mock('@/composables/useAppI18n', () => ({ useAppI18n: () => ({ t: (key: string) => key }) }))

import VideoThumb from './VideoThumb.vue'
import { useVideoPreview } from '@/composables/videoPreview'
import { MAX_POSTER_CACHE, posterCache } from '@/composables/videoPosterCache'

describe('视频缩略图', () => {
  const root = document.createElement('div')
  document.body.appendChild(root)
  let app: ReturnType<typeof createApp> | undefined
  let posterSeq = 0

  async function flush() {
    await nextTick()
    await Promise.resolve()
    await nextTick()
  }

  async function mountThumb(props: { src: string; sourceUrl?: string; autoLoadBytes?: number }) {
    app?.unmount()
    root.replaceChildren()
    app = createApp(VideoThumb, props)
    app.mount(root)
    await flush()
  }

  beforeEach(() => {
    app?.unmount()
    app = undefined
    root.replaceChildren()
    posterCache.clear()
    setActivePinia(createPinia())
    posterSeq = 0
    captureVideoPoster.mockReset()
    captureVideoPoster.mockResolvedValue(new Blob(['poster'], { type: 'image/jpeg' }))
    URL.createObjectURL = vi.fn(() => `blob:poster-${++posterSeq}`)
    URL.revokeObjectURL = vi.fn()
    class FakeIntersectionObserver {
      constructor(private cb: IntersectionObserverCallback) {}
      observe(el: Element) {
        this.cb([{ isIntersecting: true, target: el } as IntersectionObserverEntry], this as unknown as IntersectionObserver)
      }
      disconnect() {}
    }
    vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver)
    useVideoPreview().closeVideoPreview()
  })

  it('渲染缩略图而不是内嵌播放器，点击后打开弹层', async () => {
    await mountThumb({ src: 'blob:video-click', sourceUrl: '/uploads/video-click.mp4', autoLoadBytes: 1024 })

    expect(captureVideoPoster).toHaveBeenCalledTimes(1)
    expect(root.querySelector('video')).toBeNull()
    expect(root.querySelector('img')?.getAttribute('src')).toBe('blob:poster-1')

    root.querySelector('button')?.click()
    expect(useVideoPreview().request.value).toEqual({
      src: 'blob:video-click',
      sourceUrl: '/uploads/video-click.mp4',
      autoLoadBytes: 1024,
    })
  })

  it('src 变化后重新抓取首帧，并中止上一次抓取', async () => {
    let resolveFirst: ((blob: Blob) => void) | undefined
    captureVideoPoster.mockImplementationOnce(
      () =>
        new Promise<Blob>((resolve) => {
          resolveFirst = resolve
        }),
    )
    const src = ref('blob:video-src-a')
    app = createApp(
      defineComponent({
        setup() {
          return () => h(VideoThumb, { src: src.value, sourceUrl: '/uploads/video-src.mp4' })
        },
      }),
    )
    app.mount(root)
    await flush()
    expect(captureVideoPoster).toHaveBeenCalledTimes(1)
    const firstSignal = (captureVideoPoster.mock.calls[0]?.[1] as { signal?: AbortSignal })?.signal
    expect(firstSignal?.aborted).toBe(false)

    src.value = 'blob:video-src-b'
    await flush()

    expect(firstSignal?.aborted).toBe(true)
    expect(captureVideoPoster).toHaveBeenCalledTimes(2)
    expect(captureVideoPoster).toHaveBeenLastCalledWith('blob:video-src-b', expect.any(Object))
    expect(root.querySelector('img')?.getAttribute('src')).toBe('blob:poster-1')

    // 被中止的旧抓取晚到也不应覆盖新首帧
    resolveFirst?.(new Blob(['stale'], { type: 'image/jpeg' }))
    await flush()
    expect(root.querySelector('img')?.getAttribute('src')).toBe('blob:poster-1')
  })

  it('缓存已满时新抓的 blob URL 不进缓存，并在卸载时回收', async () => {
    for (let i = 0; i < MAX_POSTER_CACHE; i++) {
      posterCache.set(`blob:video-fill-${i}`, `blob:cached-${i}`)
    }

    await mountThumb({ src: 'blob:video-cache-full' })
    expect(captureVideoPoster).toHaveBeenCalledTimes(1)
    expect(root.querySelector('img')?.getAttribute('src')).toBe('blob:poster-1')

    app?.unmount()
    app = undefined
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:poster-1')

    // 该 src 没有被写进缓存，重新挂载会重新抓帧
    await mountThumb({ src: 'blob:video-cache-full' })
    expect(captureVideoPoster).toHaveBeenCalledTimes(2)
  })
})

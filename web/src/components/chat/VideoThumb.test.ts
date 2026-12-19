// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const captureVideoPoster = vi.hoisted(() => vi.fn())
vi.mock('@/composables/videoPoster', () => ({ captureVideoPoster }))
vi.mock('@/composables/useAppI18n', () => ({ useAppI18n: () => ({ t: (key: string) => key }) }))

import VideoThumb from './VideoThumb.vue'
import { useVideoPreview } from '@/composables/videoPreview'

describe('视频缩略图', () => {
  const root = document.createElement('div')
  document.body.appendChild(root)
  let app: ReturnType<typeof createApp> | undefined

  beforeEach(() => {
    app?.unmount()
    app = undefined
    root.replaceChildren()
    setActivePinia(createPinia())
    captureVideoPoster.mockReset()
    captureVideoPoster.mockResolvedValue(new Blob(['poster'], { type: 'image/jpeg' }))
    URL.createObjectURL = vi.fn(() => 'blob:poster-1')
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
    app = createApp(VideoThumb, { src: 'blob:video-1', sourceUrl: '/uploads/video-1.mp4', autoLoadBytes: 1024 })
    app.mount(root)
    await nextTick()
    await Promise.resolve()
    await nextTick()

    expect(captureVideoPoster).toHaveBeenCalledTimes(1)
    expect(root.querySelector('video')).toBeNull()
    expect(root.querySelector('img')?.getAttribute('src')).toBe('blob:poster-1')

    root.querySelector('button')?.click()
    expect(useVideoPreview().request.value).toEqual({
      src: 'blob:video-1',
      sourceUrl: '/uploads/video-1.mp4',
      autoLoadBytes: 1024,
    })
  })

  it('src 变化后重新抓取首帧', async () => {
    const src = ref('blob:video-1')
    app = createApp(
      defineComponent({
        setup() {
          return () => h(VideoThumb, { src: src.value, sourceUrl: '/uploads/video-1.mp4' })
        },
      }),
    )
    app.mount(root)
    await nextTick()
    await Promise.resolve()
    await nextTick()
    expect(captureVideoPoster).toHaveBeenCalledTimes(1)

    src.value = 'blob:video-2'
    await nextTick()
    await Promise.resolve()
    await nextTick()
    expect(captureVideoPoster).toHaveBeenCalledTimes(2)
    expect(captureVideoPoster).toHaveBeenLastCalledWith('blob:video-2', expect.any(Object))
  })
})

// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, ref, type Ref } from 'vue'

import { defaultRect, useFloatingWindow, type FloatingMinSize, type FloatingRect } from './useFloatingWindow'

describe('useFloatingWindow（rAF 合帧）', () => {
  let rafCallbacks: Map<number, FrameRequestCallback>
  let nextRafId: number
  let cancelled: number[]

  function runFrame() {
    const cbs = [...rafCallbacks.values()]
    rafCallbacks.clear()
    for (const cb of cbs) cb(performance.now())
  }

  function pointer(type: string, x: number, y: number): PointerEvent {
    // happy-dom 的 MouseEvent 构造器对 clientX/clientY 支持不稳定，直接显式定义只读属性。
    const ev = new Event(type, { bubbles: true, cancelable: true })
    Object.defineProperties(ev, {
      clientX: { value: x },
      clientY: { value: y },
      button: { value: 0 },
    })
    return ev as PointerEvent
  }

  function mountWindow(min: Ref<FloatingMinSize> = ref({ w: 340, h: 150 })) {
    const persisted = ref<FloatingRect | null>(null)
    const persistedCalls: FloatingRect[] = []
    let api!: ReturnType<typeof useFloatingWindow>
    const Comp = defineComponent({
      setup() {
        api = useFloatingWindow(min, persisted, (r) => persistedCalls.push(r))
        return () => null
      },
    })
    const host = document.createElement('div')
    document.body.appendChild(host)
    const app = createApp(Comp)
    app.mount(host)
    const unmount = () => {
      app.unmount()
      host.remove()
    }
    return { api, min, persistedCalls, unmount }
  }

  beforeEach(() => {
    window.innerWidth = 1280
    window.innerHeight = 800
    rafCallbacks = new Map()
    nextRafId = 1
    cancelled = []
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
      const id = nextRafId++
      rafCallbacks.set(id, cb)
      return id
    })
    vi.stubGlobal('cancelAnimationFrame', (id: number) => {
      cancelled.push(id)
      rafCallbacks.delete(id)
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('同一帧内多次 pointermove 只提交一次最新位置', () => {
    const { api, unmount } = mountWindow()
    api.init()
    const start = api.rect.value
    try {
      // 往左上方拖，远离右/下视口钳制边界（默认位置距右边界仅 20px）。
      api.startDrag(pointer('pointerdown', 400, 300))
      window.dispatchEvent(pointer('pointermove', 390, 295))
      window.dispatchEvent(pointer('pointermove', 370, 275))

      // rAF 触发前不反复改响应式 rect，避免每次 pointermove 重渲染整棵浮层树。
      expect(api.rect.value).toEqual(start)
      expect(rafCallbacks.size).toBe(1)

      runFrame()
      expect(api.rect.value.x).toBe(start.x - 30)
      expect(api.rect.value.y).toBe(start.y - 25)
      expect(rafCallbacks.size).toBe(0)
      window.dispatchEvent(pointer('pointerup', 370, 275))
    } finally {
      unmount()
    }
  })

  it('松手时同步 flush 最新拖动位置并只持久化一次', () => {
    const { api, persistedCalls, unmount } = mountWindow()
    api.init()
    const start = api.rect.value
    try {
      api.startDrag(pointer('pointerdown', 400, 300))
      window.dispatchEvent(pointer('pointermove', 360, 270))
      // 尚未跑 rAF 就松手：rect 与持久化都必须是松手前的最后一次位置，不能回退。
      window.dispatchEvent(pointer('pointerup', 360, 270))

      expect(api.rect.value.x).toBe(start.x - 40)
      expect(api.rect.value.y).toBe(start.y - 30)
      expect(persistedCalls).toEqual([{ ...api.rect.value }])
      expect(cancelled.length).toBe(1)
      runFrame()
      expect(api.rect.value.x).toBe(start.x - 40)
    } finally {
      unmount()
    }
  })

  it('缩放同帧合帧，卸载取消待执行帧并解绑监听', () => {
    const { api, persistedCalls, unmount } = mountWindow()
    api.init()
    const start = api.rect.value
    api.startResize('se', pointer('pointerdown', start.x + start.w, start.y + start.h))
    window.dispatchEvent(pointer('pointermove', start.x + start.w + 10, start.y + start.h + 10))
    window.dispatchEvent(pointer('pointermove', start.x + start.w + 30, start.y + start.h + 40))
    unmount()

    expect(rafCallbacks.size).toBe(0)
    expect(api.rect.value).toEqual(start)
    expect(persistedCalls).toHaveLength(0)

    // 卸载后再派发事件不会触发已解绑的监听器。
    window.dispatchEvent(pointer('pointermove', 10, 10))
    window.dispatchEvent(pointer('pointerup', 10, 10))
    expect(persistedCalls).toHaveLength(0)
    expect(defaultRect({ w: 340, h: 150 }).w).toBeGreaterThanOrEqual(340)
  })
})

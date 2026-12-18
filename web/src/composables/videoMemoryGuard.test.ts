// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MB_BYTES, PAGE_MEMORY_LIMIT_BYTES } from '@/config/videoPreference'
import {
  VIDEO_MEMORY_WARNING_KEY,
  clearVideoMemoryWarning,
  isPageMemoryExceeded,
  readPageMemory,
  readVideoMemoryWarning,
  startVideoMemoryGuard,
} from './videoMemoryGuard'

describe('页面 JS 堆保险', () => {
  const original = Object.getOwnPropertyDescriptor(performance, 'memory')
  let recover: ReturnType<typeof vi.fn<() => boolean>>
  let persist: ReturnType<typeof vi.fn<(tab: string, maxMB: number) => boolean>>
  let reload: ReturnType<typeof vi.fn<() => void>>
  let stop: (() => void) | undefined

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-18T12:00:00Z'))
    localStorage.clear()
    sessionStorage.clear()
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    recover = vi.fn(() => true)
    persist = vi.fn((tab: string, maxMB: number) => {
      sessionStorage.setItem(VIDEO_MEMORY_WARNING_KEY, JSON.stringify({ tab, maxMB, createdAt: Date.now() }))
      return true
    })
    reload = vi.fn()
  })

  afterEach(() => {
    stop?.()
    stop = undefined
    vi.useRealTimers()
    if (original) Object.defineProperty(performance, 'memory', original)
    else delete (performance as unknown as { memory?: unknown }).memory
  })

  function memory(used: number, limit = 4096 * MB_BYTES): () => { used: number; limit: number } {
    const reading = { usedJSHeapSize: used, jsHeapSizeLimit: limit }
    Object.defineProperty(performance, 'memory', { configurable: true, get: () => reading })
    return () => ({ used, limit })
  }

  function run(read: () => { used: number; limit: number }) {
    stop = startVideoMemoryGuard({
      recover,
      needsRecovery: () => true,
      persistWarning: persist,
      reload,
      memory: read,
    })
  }

  it.each([
    [PAGE_MEMORY_LIMIT_BYTES - 1, 4096, false],
    [PAGE_MEMORY_LIMIT_BYTES, 4096, true],
    [PAGE_MEMORY_LIMIT_BYTES + 1, 4096, true],
    [600 * MB_BYTES, 512, true],
    [600 * MB_BYTES, 4096, false],
    [800 * MB_BYTES, 1024, false],
    [Math.floor(1024 * MB_BYTES * 0.85), 1024, true],
  ])('按 2048 MB 或更低的实际堆上限判断：used=%d / limit=%d', (used, limitMB) => {
    expect(isPageMemoryExceeded({ used, limit: limitMB * MB_BYTES })).toBe(
      used >= Math.min(PAGE_MEMORY_LIMIT_BYTES, Math.floor(limitMB * MB_BYTES * 0.85)),
    )
  })

  it('浏览器不支持或不提供有效采样时不做推测', () => {
    expect(readPageMemory()).toBeNull()
    expect(isPageMemoryExceeded(null)).toBe(false)
    memory(NaN)
    expect(readPageMemory()).toBeNull()
    memory(5 * MB_BYTES, 0)
    expect(readPageMemory()).toBeNull()
  })

  it('接近上限但未达到时不恢复、不提示、不刷新', () => {
    run(memory(PAGE_MEMORY_LIMIT_BYTES - 2))
    vi.advanceTimersByTime(10_000)
    expect(recover).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
  })

  it('已恢复默认值且自动加载关闭时，即使堆仍高也不循环刷新', () => {
    stop = startVideoMemoryGuard({
      recover,
      needsRecovery: () => false,
      persistWarning: persist,
      reload,
      memory: memory(PAGE_MEMORY_LIMIT_BYTES),
    })
    vi.advanceTimersByTime(20_000)
    expect(recover).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
  })

  it('命中后先持久化重置，再暂存提示、刷新；不重复刷新', () => {
    localStorage.setItem('mc_video_autoload', JSON.stringify({ enabled: true, maxMB: 800 }))
    const read = memory(PAGE_MEMORY_LIMIT_BYTES)
    recover.mockImplementation(() => {
      localStorage.setItem('mc_video_autoload', JSON.stringify({ enabled: false, maxMB: 15 }))
      return true
    })
    run(read)
    vi.advanceTimersByTime(5_000)
    expect(JSON.parse(localStorage.getItem('mc_video_autoload')!)).toEqual({ enabled: false, maxMB: 15 })
    const tab = sessionStorage.getItem('mc_video_memory_tab')
    expect(readVideoMemoryWarning(tab)).toBe('15')
    expect(readVideoMemoryWarning('another-tab')).toBeNull()
    expect(reload).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(60_000)
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('后台不处理，切回前台立即检测', async () => {
    let mode = 'hidden'
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => mode })
    run(memory(PAGE_MEMORY_LIMIT_BYTES))
    vi.advanceTimersByTime(10_000)
    expect(reload).not.toHaveBeenCalled()
    mode = 'visible'
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(0)
    expect(recover).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('持久化或暂存任一步失败时不刷新，重新检查并重试', async () => {
    run(memory(PAGE_MEMORY_LIMIT_BYTES))
    recover.mockReturnValueOnce(false)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(reload).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(5_000)
    expect(recover).toHaveBeenCalledTimes(2)
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('过期或已展示过的刷新提示不再重放', async () => {
    run(memory(PAGE_MEMORY_LIMIT_BYTES))
    await vi.advanceTimersByTimeAsync(5_000)
    const tab = sessionStorage.getItem('mc_video_memory_tab')
    expect(readVideoMemoryWarning(tab)).toBe('15')
    clearVideoMemoryWarning()
    expect(readVideoMemoryWarning(tab)).toBeNull()
    expect(readVideoMemoryWarning(tab)).toBeNull()
  })

  it('超时未消费的旧提示被丢弃', async () => {
    run(memory(PAGE_MEMORY_LIMIT_BYTES))
    await vi.advanceTimersByTimeAsync(5_000)
    vi.advanceTimersByTime(60_001)
    expect(readVideoMemoryWarning(sessionStorage.getItem('mc_video_memory_tab'))).toBeNull()
    expect(sessionStorage.getItem(VIDEO_MEMORY_WARNING_KEY)).toBeNull()
  })
})

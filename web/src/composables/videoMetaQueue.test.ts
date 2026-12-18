import { afterEach, describe, expect, it, vi } from 'vitest'
import { VIDEO_META_CONCURRENCY, acquireVideoMetaSlot } from './videoMetaQueue'

describe('视频大小探测并发队列', () => {
  const cleanup: Array<() => void> = []
  afterEach(() => {
    for (const f of cleanup) f()
    cleanup.length = 0
  })
  function slot(signal?: AbortSignal) {
    const s = acquireVideoMetaSlot(signal)
    cleanup.push(s.cancel)
    void s.ready.catch(() => undefined)
    return s
  }

  it('最多同时放行 2 个，取消排队或释放名额不会泄漏并发额度', async () => {
    const a = slot()
    const b = slot()
    const c = slot()
    const d = slot()
    const e = slot()
    let third = false
    let fourth = false
    let fifth = false
    await Promise.all([a.ready, b.ready])
    void c.ready.then(() => third = true)
    void d.ready.then(() => fourth = true)
    void e.ready.then(() => fifth = true)
    await Promise.resolve()
    expect(third).toBe(false)
    expect(fourth).toBe(false)
    a.cancel()
    await c.ready
    for (let i = 0; i < 4; i++) await Promise.resolve()
    expect(third).toBe(true)
    expect(fourth).toBe(false)
    expect(fifth).toBe(false)
    b.cancel()
    await d.ready
    for (let i = 0; i < 4; i++) await Promise.resolve()
    expect(fourth).toBe(true)
    expect(fifth).toBe(false)
    d.cancel()
    await e.ready
    for (let i = 0; i < 4; i++) await Promise.resolve()
    expect(fifth).toBe(true)
    e.cancel()
    a.cancel() // 释放幂等
    e.cancel()
    expect(VIDEO_META_CONCURRENCY).toBe(2)
  })

  it('取消排队移除对应回调，不干扰后续名额', async () => {
    const a = slot()
    const b = slot()
    const c = slot()
    const d = slot()
    let third = false
    let fourth = false
    const blocked = vi.fn()
    void c.ready.then(() => third = true, blocked)
    void d.ready.then(() => fourth = true)
    c.cancel()
    await Promise.resolve()
    expect(third).toBe(false)
    expect(blocked).toHaveBeenCalledTimes(1)
    a.cancel()
    await d.ready
    for (let i = 0; i < 4; i++) await Promise.resolve()
    expect(fourth).toBe(true)
    b.cancel()
  })

  it('AbortSignal 中断排队，已到名额后中断可释放', async () => {
    const a = slot()
    const b = slot()
    const first = new AbortController()
    const c = slot(first.signal)
    const second = new AbortController()
    const d = slot(second.signal)
    first.abort()
    await Promise.resolve()
    await expect(c.ready).rejects.toMatchObject({ name: 'AbortError' })
    a.cancel()
    await d.ready
    second.abort()
    b.cancel()
    await expect(d.ready).resolves.toBeUndefined()
  })
})

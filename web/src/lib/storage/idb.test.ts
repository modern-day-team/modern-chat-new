import { afterEach, describe, expect, it, vi } from 'vitest'

import { createIdbOpener, type IdbOpener } from './idb'

/**
 * 用最小假实现驱动回调：真实 IndexedDB 在 node 环境不存在，而这段代码的价值
 * 恰恰在「打开失败/被阻塞/版本变更」这些异常分支上，所以手动触发回调比绕开
 * 分支更有意义。
 */
interface FakeRequest {
  result: IDBDatabase
  onupgradeneeded: (() => void) | null
  onsuccess: (() => void) | null
  onerror: (() => void) | null
  onblocked: (() => void) | null
}

function fakeDb(): IDBDatabase {
  return { close: vi.fn() } as unknown as IDBDatabase
}

function fakeRequest(db: IDBDatabase): FakeRequest {
  return { result: db, onupgradeneeded: null, onsuccess: null, onerror: null, onblocked: null }
}

function stubOpen(impl: () => FakeRequest) {
  const open = vi.fn(impl)
  vi.stubGlobal('indexedDB', { open })
  return open
}

function newOpener(upgrade: (db: IDBDatabase) => void = () => {}): IdbOpener {
  return createIdbOpener({ name: 'test-db', version: 1, upgrade })
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('createIdbOpener', () => {
  it('环境没有 indexedDB 时返回 null', async () => {
    expect(await newOpener()()).toBeNull()
  })

  it('打开成功时复用同一个连接', async () => {
    const db = fakeDb()
    const request = fakeRequest(db)
    const open = stubOpen(() => request)
    const opener = newOpener()

    const first = opener()
    request.onsuccess?.()
    expect(await first).toBe(db)
    expect(await opener()).toBe(db)
    expect(open).toHaveBeenCalledTimes(1)
  })

  it('open 抛错降级为 null，且失败结果不缓存', async () => {
    const open = vi.fn((): FakeRequest => {
      throw new Error('打开被拒绝')
    })
    vi.stubGlobal('indexedDB', { open })
    const opener = newOpener()

    expect(await opener()).toBeNull()

    const db = fakeDb()
    const request = fakeRequest(db)
    open.mockImplementation(() => request)
    const retry = opener()
    request.onsuccess?.()
    expect(await retry).toBe(db)
    expect(open).toHaveBeenCalledTimes(2)
  })

  it('onerror 与 onblocked 都降级为 null 并允许重试', async () => {
    for (const event of ['onerror', 'onblocked'] as const) {
      const db = fakeDb()
      const request = fakeRequest(db)
      const open = stubOpen(() => request)
      const opener = newOpener()

      const pending = opener()
      request[event]?.()
      expect(await pending).toBeNull()

      const again = fakeRequest(fakeDb())
      open.mockImplementation(() => again)
      const retry = opener()
      again.onsuccess?.()
      expect(await retry).not.toBeNull()
      vi.unstubAllGlobals()
    }
  })

  it('版本变更时关库，下次调用重新打开', async () => {
    const db = fakeDb()
    const request = fakeRequest(db)
    const open = stubOpen(() => request)
    const opener = newOpener()

    const first = opener()
    request.onsuccess?.()
    expect(await first).toBe(db)

    ;(db as unknown as { onversionchange: (() => void) | null }).onversionchange?.()
    expect(db.close).toHaveBeenCalled()

    const nextDb = fakeDb()
    const nextRequest = fakeRequest(nextDb)
    open.mockImplementation(() => nextRequest)
    const next = opener()
    nextRequest.onsuccess?.()
    expect(await next).toBe(nextDb)
    expect(open).toHaveBeenCalledTimes(2)
  })

  it('onblocked 之后迟到的 onsuccess 会立即关库，不泄漏连接', async () => {
    const db = fakeDb()
    const request = fakeRequest(db)
    stubOpen(() => request)
    const opener = newOpener()

    const pending = opener()
    request.onblocked?.()
    expect(await pending).toBeNull()
    request.onsuccess?.()
    expect(db.close).toHaveBeenCalled()
  })

  it('升级回调在 onupgradeneeded 时执行；回调抛错不影响后续打开', async () => {
    const db = fakeDb()
    const request = fakeRequest(db)
    stubOpen(() => request)
    const upgrade = vi.fn(() => {
      throw new Error('建表失败')
    })
    const opener = newOpener(upgrade)

    const pending = opener()
    request.onupgradeneeded?.()
    request.onsuccess?.()

    expect(upgrade).toHaveBeenCalledWith(db)
    expect(await pending).toBe(db)
  })
})
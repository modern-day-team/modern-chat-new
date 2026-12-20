// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'

import {
  MESSAGE_CACHE_TTL_MS,
  clearMessageCache,
  isMessageCacheFresh,
  loadCachedMessages,
  saveCachedMessages,
} from './messageCache'

describe('消息本地缓存', () => {
  it('按 TTL 判断缓存是否仍有效', () => {
    const now = 1_700_000_000_000
    expect(isMessageCacheFresh(now, now)).toBe(true)
    expect(isMessageCacheFresh(now - MESSAGE_CACHE_TTL_MS + 1, now)).toBe(true)
    expect(isMessageCacheFresh(now - MESSAGE_CACHE_TTL_MS - 1, now)).toBe(false)
    expect(isMessageCacheFresh(Number.NaN, now)).toBe(false)
  })

  it('无 IndexedDB 环境下降级为空操作，不抛错', async () => {
    vi.stubGlobal('indexedDB', undefined)
    await expect(loadCachedMessages('u:1', 1)).resolves.toBeNull()
    await expect(saveCachedMessages('u:1', 1, [], false)).resolves.toBeUndefined()
    await expect(clearMessageCache()).resolves.toBeUndefined()
  })
})

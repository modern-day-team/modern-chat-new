// @vitest-environment happy-dom
import 'fake-indexeddb/auto'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { Message } from '@/types/proto'
import {
  MESSAGE_CACHE_TTL_MS,
  clearMessageCache,
  isMessageCacheFresh,
  loadCachedMessages,
  saveCachedMessages,
} from './messageCache'

function makeMsg(id: number, content = `m${id}`): Message {
  return {
    id,
    conversationId: 1,
    senderId: 1,
    senderNickname: 'a',
    msgType: 'text',
    content,
    createdAt: '2026-01-01T00:00:00Z',
  } as unknown as Message
}

describe('消息本地缓存', () => {
  beforeEach(async () => {
    await clearMessageCache()
    vi.restoreAllMocks()
  })

  it('按 TTL 判断缓存是否仍有效', () => {
    const now = 1_700_000_000_000
    expect(isMessageCacheFresh(now, now)).toBe(true)
    expect(isMessageCacheFresh(now - MESSAGE_CACHE_TTL_MS + 1, now)).toBe(true)
    expect(isMessageCacheFresh(now - MESSAGE_CACHE_TTL_MS - 1, now)).toBe(false)
    expect(isMessageCacheFresh(Number.NaN, now)).toBe(false)
  })

  it('同账号可读回，跨账号 scope 隔离', async () => {
    await saveCachedMessages('u:1', 7, [makeMsg(1), makeMsg(2)], true)

    const mine = await loadCachedMessages('u:1', 7)
    expect(mine?.messages.map((m) => m.id)).toEqual([1, 2])
    expect(mine?.hasMore).toBe(true)

    const other = await loadCachedMessages('u:2', 7)
    expect(other).toBeNull()
  })

  it('超过 TTL 的缓存视为过期', async () => {
    await saveCachedMessages('u:1', 8, [makeMsg(3)], false)
    const realNow = Date.now()
    vi.spyOn(Date, 'now').mockReturnValue(realNow + MESSAGE_CACHE_TTL_MS + 1)
    expect(await loadCachedMessages('u:1', 8)).toBeNull()
  })

  it('clearMessageCache 与在途 save 竞争后不会留下明文', async () => {
    const saving = saveCachedMessages('u:1', 9, [makeMsg(4)], false)
    const clearing = clearMessageCache()
    await Promise.all([saving, clearing])
    expect(await loadCachedMessages('u:1', 9)).toBeNull()
  })
})

// @vitest-environment happy-dom
import 'fake-indexeddb/auto'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { Message } from '@/types/proto'
import {
  MESSAGE_CACHE_DB_VERSION,
  MESSAGE_CACHE_TTL_MS,
  clearMessageCache,
  isMessageCacheFresh,
  loadAllCachedMessages,
  loadCachedMessages,
  saveCachedMessages,
} from './messageCache'

const DB_NAME = 'mc-message-cache'
const STORE = 'messages'

function makeMsg(id: number, content = `m${id}`): Message {
  return {
    id,
    conversationId: 1,
    senderId: 1,
    clientMsgId: `client-${id}`,
    msgType: 'text',
    content,
    isRecalled: false,
    createdAt: '2026-01-01T00:00:00Z',
  }
}

function readRawRecord(key: string): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(DB_NAME, MESSAGE_CACHE_DB_VERSION)
    request.onsuccess = () => {
      const db = request.result
      const get = db.transaction(STORE, 'readonly').objectStore(STORE).get(key)
      get.onsuccess = () => {
        db.close()
        resolve(get.result)
      }
      get.onerror = () => {
        db.close()
        reject(get.error)
      }
    }
    request.onerror = () => reject(request.error)
  })
}

function countRecords(): Promise<number> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(DB_NAME, MESSAGE_CACHE_DB_VERSION)
    request.onsuccess = () => {
      const db = request.result
      const count = db.transaction(STORE, 'readonly').objectStore(STORE).count()
      count.onsuccess = () => {
        db.close()
        resolve(count.result)
      }
      count.onerror = () => {
        db.close()
        reject(count.error)
      }
    }
    request.onerror = () => reject(request.error)
  })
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

  it('过期记录在读取时被实际删除', async () => {
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open(DB_NAME, MESSAGE_CACHE_DB_VERSION)
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => reject(req.error)
    })
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE, 'readwrite')
      tx.objectStore(STORE).put({
        key: 'u:1:7',
        messages: [makeMsg(1)],
        hasMore: false,
        savedAt: 0,
      })
      tx.oncomplete = () => resolve()
      tx.onerror = () => reject(tx.error)
    })
    db.close()
    await expect(loadCachedMessages('u:1', 7)).resolves.toBeNull()
    expect(await readRawRecord('u:1:7')).toBeUndefined()
  })

  it('loadAllCachedMessages 按账号过滤并忽略过期记录', async () => {
    await saveCachedMessages('u:1', 1, [makeMsg(1)], false)
    await saveCachedMessages('u:1', 2, [makeMsg(2)], true)
    await saveCachedMessages('u:2', 3, [makeMsg(3)], false)
    const db = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open(DB_NAME, MESSAGE_CACHE_DB_VERSION)
      req.onsuccess = () => resolve(req.result)
      req.onerror = () => reject(req.error)
    })
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(STORE, 'readwrite')
      tx.objectStore(STORE).put({
        key: 'u:1:9',
        messages: [makeMsg(9)],
        hasMore: false,
        savedAt: 0,
      })
      tx.oncomplete = () => resolve()
      tx.onerror = () => reject(tx.error)
    })
    db.close()
    const rows = await loadAllCachedMessages('u:1')
    expect(rows.map((r) => r.convId).sort()).toEqual([1, 2])
    expect(rows.some((r) => r.convId === 9)).toBe(false)
  })

  it('clear 与在途 save 竞争后不残留明文', async () => {
    // 先让 dbPromise 就绪，再让 save 与 clear 并发（两种完成顺序都不得留下明文）
    await loadCachedMessages('u:1', 10)
    const saving = saveCachedMessages('u:1', 10, [makeMsg(5)], false)
    const clearing = clearMessageCache()
    await Promise.all([saving, clearing])
    // 两种完成顺序都不得留下明文：save 先完成会被 clear 清掉，clear 先完成则 save 因 epoch 失配被丢弃
    expect(await readRawRecord('u:1:10')).toBeUndefined()

    // clear 完成后正常写入仍生效
    await saveCachedMessages('u:1', 10, [makeMsg(6)], false)
    const got = await loadCachedMessages('u:1', 10)
    expect(got?.messages.map((m) => m.id)).toEqual([6])
  })

  it('v1（convId keyPath）升级到 v2 后重建 store，读写正常', async () => {
    // 造一个旧版本库：
    await new Promise<void>((resolve, reject) => {
      const del = indexedDB.deleteDatabase(DB_NAME)
      del.onsuccess = () => {
        const request = indexedDB.open(DB_NAME, 1)
        request.onupgradeneeded = () => {
          request.result
            .createObjectStore(STORE, { keyPath: 'convId' })
            .put({ convId: 1, messages: [], hasMore: false, savedAt: Date.now() })
        }
        request.onsuccess = () => {
          request.result.close()
          resolve()
        }
        request.onerror = () => reject(request.error)
      }
      del.onerror = () => reject(del.error)
    })
    vi.resetModules()
    const mod = await import('./messageCache')
    // 旧库数据不继承（v1 无 keyPath 兼容），但新的读写正常
    expect(await mod.loadCachedMessages('u:1', 1)).toBeNull()
    // 升级后 store 已按新 keyPath 重建，旧 v1 记录不残留
    expect(await countRecords()).toBe(0)
    const keyPath = await new Promise<IDBValidKey | string | string[] | null>((resolve, reject) => {
      const request = indexedDB.open(DB_NAME, MESSAGE_CACHE_DB_VERSION)
      request.onsuccess = () => {
        const db = request.result
        const tx = db.transaction(STORE, 'readonly')
        resolve(tx.objectStore(STORE).keyPath)
        db.close()
      }
      request.onerror = () => reject(request.error)
    })
    expect(keyPath).toBe('key')
    await mod.saveCachedMessages('u:1', 1, [makeMsg(9)], false)
    const got = await mod.loadCachedMessages('u:1', 1)
    expect(got?.messages.map((m) => m.id)).toEqual([9])
  })

  it('无 IndexedDB 环境下降级为空操作', async () => {
    vi.resetModules()
    vi.stubGlobal('indexedDB', undefined)
    const mod = await import('./messageCache')
    await expect(mod.loadCachedMessages('u:1', 1)).resolves.toBeNull()
    await expect(mod.saveCachedMessages('u:1', 1, [], false)).resolves.toBeUndefined()
    await expect(mod.clearMessageCache()).resolves.toBeUndefined()
    vi.unstubAllGlobals()
  })
})

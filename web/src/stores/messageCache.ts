import type { Message } from '@/types/proto'

/**
 * 会话消息本地缓存（IndexedDB）：按「账号:会话」存已落库的消息（含解密后的明文），
 * 刷新/重开会话时直接读取本地，不再每次向服务器拉第一页并重复解密。
 * 只缓存已落库消息（pending 不缓存）；解密中的消息存原密文，下次合并时再解。
 */
const DB_NAME = 'mc-message-cache'
export const MESSAGE_CACHE_DB_VERSION = 2
const DB_VERSION = MESSAGE_CACHE_DB_VERSION
const STORE = 'messages'
/** 缓存有效期：超过后视为过期，回退到向服务器拉取，避免旧快照长期盖住服务端状态 */
export const MESSAGE_CACHE_TTL_MS = 24 * 60 * 60 * 1000

/** 缓存是否仍在有效期内（超过 TTL 视为过期，回退服务器拉取） */
export function isMessageCacheFresh(savedAt: number, now: number = Date.now()): boolean {
  return Number.isFinite(savedAt) && now - savedAt <= MESSAGE_CACHE_TTL_MS
}

interface MessageCacheRecord {
  key: string
  messages: Message[]
  hasMore: boolean
  savedAt: number
}

let dbPromise: Promise<IDBDatabase | null> | null = null
/** 清理/登出时递增：清理之后才落地的写入一律丢弃，避免明文在登出后被写回 */
let cacheEpoch = 0

// 本地搜索需要遍历整个缓存；短 TTL 复用结果，避免每次按键都 getAll 反序列化全库。
const ALL_CACHE_TTL_MS = 5_000
let allRowsCache: {
  scope: string
  at: number
  rows: Array<{ convId: number; messages: Message[] }>
} | null = null

function openDB(): Promise<IDBDatabase | null> {
  if (dbPromise) return dbPromise
  const pending = new Promise<IDBDatabase | null>((resolve) => {
    if (typeof indexedDB === 'undefined') {
      resolve(null)
      return
    }
    try {
      const request = indexedDB.open(DB_NAME, DB_VERSION)
      request.onupgradeneeded = () => {
        const db = request.result
        // v1 曾以 convId 作 keyPath；切到「账号:会话」组合键后重建 store，旧库不迁移（可再拉取）
        if (db.objectStoreNames.contains(STORE)) db.deleteObjectStore(STORE)
        db.createObjectStore(STORE, { keyPath: 'key' })
      }
      request.onsuccess = () => {
        const db = request.result
        db.onversionchange = () => {
          db.close()
          dbPromise = null
        }
        resolve(db)
      }
      request.onerror = () => resolve(null)
      request.onblocked = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
  dbPromise = pending
  // 打开失败不永久缓存，下次调用重试
  void pending.then((db) => {
    if (!db && dbPromise === pending) dbPromise = null
  })
  return pending
}

function recordKey(scope: string, convId: number): string {
  return `${scope}:${convId}`
}

export async function loadCachedMessages(
  scope: string,
  convId: number,
): Promise<{ messages: Message[]; hasMore: boolean } | null> {
  const db = await openDB()
  if (!db) return null
  return new Promise((resolve) => {
    try {
      const store = db.transaction(STORE, 'readwrite').objectStore(STORE)
      const key = recordKey(scope, convId)
      const request = store.get(key)
      request.onsuccess = () => {
        const record = request.result as MessageCacheRecord | undefined
        if (!record || !Array.isArray(record.messages)) {
          resolve(null)
          return
        }
        if (!isMessageCacheFresh(record.savedAt)) {
          // 过期记录直接删除，避免旧明文长期驻留 IndexedDB
          store.delete(key)
          resolve(null)
          return
        }
        resolve({ messages: record.messages, hasMore: !!record.hasMore })
      }
      request.onerror = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

export async function saveCachedMessages(
  scope: string,
  convId: number,
  messages: Message[],
  hasMore: boolean,
): Promise<void> {
  allRowsCache = null
  const epoch = cacheEpoch
  const db = await openDB()
  if (!db || epoch !== cacheEpoch) return
  let plain: Message[]
  try {
    // 取纯数据副本：Vue 响应式 Proxy 直接写 IndexedDB 可能克隆失败
    plain = JSON.parse(JSON.stringify(messages)) as Message[]
  } catch {
    return
  }
  const record: MessageCacheRecord = {
    key: recordKey(scope, convId),
    messages: plain,
    hasMore,
    savedAt: Date.now(),
  }
  return new Promise((resolve) => {
    if (epoch !== cacheEpoch) {
      resolve()
      return
    }
    try {
      const tx = db.transaction(STORE, 'readwrite')
      tx.objectStore(STORE).put(record)
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
      tx.onabort = () => resolve()
    } catch {
      resolve()
    }
  })
}

/** 读取当前账号作用域下所有仍新鲜的缓存消息（用于 E2EE 本地搜索）。 */
export async function loadAllCachedMessages(
  scope: string,
): Promise<Array<{ convId: number; messages: Message[] }>> {
  if (
    allRowsCache &&
    allRowsCache.scope === scope &&
    Date.now() - allRowsCache.at < ALL_CACHE_TTL_MS
  ) {
    return allRowsCache.rows
  }
  const db = await openDB()
  if (!db) return []
  const prefix = `${scope}:`
  const epoch = cacheEpoch
  return new Promise((resolve) => {
    try {
      const tx = db.transaction(STORE, 'readwrite')
      const store = tx.objectStore(STORE)
      const request = store.getAll()
      request.onsuccess = () => {
        const rows = (request.result ?? []) as MessageCacheRecord[]
        const out: Array<{ convId: number; messages: Message[] }> = []
        for (const row of rows) {
          if (!row || typeof row.key !== 'string') continue
          if (!Array.isArray(row.messages) || !isMessageCacheFresh(row.savedAt)) {
            // 顺手清理过期记录，避免旧明文长期驻留 IndexedDB
            if (typeof row.key === 'string') store.delete(row.key)
            continue
          }
          if (!row.key.startsWith(prefix)) continue
          const convId = Number(row.key.slice(prefix.length))
          if (!Number.isFinite(convId)) continue
          out.push({ convId, messages: row.messages })
        }
        if (epoch === cacheEpoch) allRowsCache = { scope, at: Date.now(), rows: out }
        resolve(out)
      }
      request.onerror = () => resolve([])
    } catch {
      resolve([])
    }
  })
}

export async function clearMessageCache(): Promise<void> {
  cacheEpoch += 1
  allRowsCache = null
  const db = await openDB()
  if (!db) return
  return new Promise((resolve) => {
    try {
      const tx = db.transaction(STORE, 'readwrite')
      tx.objectStore(STORE).clear()
      tx.oncomplete = () => resolve()
      tx.onerror = () => resolve()
    } catch {
      resolve()
    }
  })
}

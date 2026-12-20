import type { Message } from '@/types/proto'

/**
 * 会话消息本地缓存（IndexedDB）：按会话存已落库的消息（含解密后的明文），
 * 刷新/重开会话时直接读取本地，不再每次向服务器拉第一页并重复解密。
 * 只缓存已落库消息（pending 不缓存），解密占位文案不缓存。
 */
const DB_NAME = 'mc-message-cache'
const DB_VERSION = 1
const STORE = 'messages'

interface MessageCacheRecord {
  convId: number
  messages: Message[]
  hasMore: boolean
  savedAt: number
}

let dbPromise: Promise<IDBDatabase | null> | null = null

function openDB(): Promise<IDBDatabase | null> {
  if (dbPromise) return dbPromise
  dbPromise = new Promise((resolve) => {
    if (typeof indexedDB === 'undefined') {
      resolve(null)
      return
    }
    try {
      const request = indexedDB.open(DB_NAME, DB_VERSION)
      request.onupgradeneeded = () => {
        const db = request.result
        if (!db.objectStoreNames.contains(STORE)) db.createObjectStore(STORE, { keyPath: 'convId' })
      }
      request.onsuccess = () => resolve(request.result)
      request.onerror = () => resolve(null)
      request.onblocked = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
  return dbPromise
}

export async function loadCachedMessages(
  convId: number,
): Promise<{ messages: Message[]; hasMore: boolean } | null> {
  const db = await openDB()
  if (!db) return null
  return new Promise((resolve) => {
    try {
      const request = db.transaction(STORE, 'readonly').objectStore(STORE).get(convId)
      request.onsuccess = () => {
        const record = request.result as MessageCacheRecord | undefined
        resolve(
          record && Array.isArray(record.messages)
            ? { messages: record.messages, hasMore: !!record.hasMore }
            : null,
        )
      }
      request.onerror = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

export async function saveCachedMessages(
  convId: number,
  messages: Message[],
  hasMore: boolean,
): Promise<void> {
  const db = await openDB()
  if (!db) return
  // 取纯数据副本：Vue 响应式 Proxy 直接写 IndexedDB 可能克隆失败
  const plain = JSON.parse(JSON.stringify(messages)) as Message[]
  const record: MessageCacheRecord = { convId, messages: plain, hasMore, savedAt: Date.now() }
  return new Promise((resolve) => {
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

export async function clearMessageCache(): Promise<void> {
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

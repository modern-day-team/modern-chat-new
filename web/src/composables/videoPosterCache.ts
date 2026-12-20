/** 视频首帧缩略图缓存：src → objectURL，跨消息共享；限制条数防止内存膨胀。 */
export const MAX_POSTER_CACHE = 60
export const posterCache = new Map<string, string>()

const DB_NAME = 'mc-video-poster-cache'
const DB_VERSION = 1
const STORE = 'posters'
/** 持久化上限：只保留最近的首帧，避免无限占用本地存储。 */
const MAX_PERSISTED = 300

let dbPromise: Promise<IDBDatabase | null> | null = null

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
        if (!db.objectStoreNames.contains(STORE)) {
          db.createObjectStore(STORE, { keyPath: 'src' })
        }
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
  void pending.then((db) => {
    if (!db && dbPromise === pending) dbPromise = null
  })
  return pending
}

/** 读取首帧的本地持久化副本；过期/不存在/异常一律返回 null 回退抓帧。 */
export async function loadPersistedPoster(src: string): Promise<Blob | null> {
  if (!src) return null
  const db = await openDB()
  if (!db) return null
  return new Promise((resolve) => {
    try {
      const request = db.transaction(STORE, 'readonly').objectStore(STORE).get(src)
      request.onsuccess = () => {
        const blob = request.result?.blob
        resolve(blob instanceof Blob && blob.size > 0 ? blob : null)
      }
      request.onerror = () => resolve(null)
    } catch {
      resolve(null)
    }
  })
}

/** 持久化首帧；超过上限时按保存时间清理最旧条目。失败静默忽略。 */
export async function persistPoster(src: string, blob: Blob): Promise<void> {
  if (!src || !blob || blob.size === 0) return
  const db = await openDB()
  if (!db) return
  try {
    const tx = db.transaction(STORE, 'readwrite')
    const store = tx.objectStore(STORE)
    store.put({ src, blob, savedAt: Date.now() })
    const countReq = store.count()
    countReq.onsuccess = () => {
      const overflow = countReq.result - MAX_PERSISTED
      if (overflow <= 0) return
      const cursorReq = store.indexNames.contains('savedAt')
        ? store.index('savedAt').openCursor()
        : store.openCursor()
      let removed = 0
      cursorReq.onsuccess = () => {
        const cursor = cursorReq.result
        if (!cursor || removed >= overflow) return
        cursor.delete()
        removed += 1
        cursor.continue()
      }
    }
  } catch {
    /* IndexedDB 不可用或配额不足：下次重新抓帧即可 */
  }
}

/**
 * 发送端本地文件缓存（IndexedDB）。
 *
 * 目的：本客户端刚上传过的文件，在同一个浏览器里再次渲染时直接用本地 Blob，
 * 不再回源下载 —— 省 CDN 流量与带宽，断网时自己也还能看到刚发出去的图/音/视频。
 *
 * 边界（保守）：
 *   - 只缓存"本客户端自己上传成功"的文件（写入点在 uploadWithProgress 成功之后），
 *     不对任何看到的远端 URL 做全量 CDN 缓存。
 *   - 有容量上限，超出按最近最少使用（LRU）淘汰；同一 URL 覆盖写会刷新时间戳。
 *   - 任何失败（隐私模式、配额不足、结构损坏）一律静默降级为原 URL。
 *
 * 库名故意与 e2ee 的 `modernchat-e2ee` 区分开：清空上传缓存不能碰密钥库。
 */

const DB_NAME = 'modernchat-upload-cache'
const DB_VERSION = 1
const STORE = 'files'

/** 缓存总容量上限：512 MB。超过就按 LRU 淘汰最旧的记录。 */
export const UPLOAD_CACHE_MAX_BYTES = 512 * 1024 * 1024

export interface UploadCacheStats {
  /** 已缓存的文件条数 */
  count: number
  /** 已缓存内容的总字节数 */
  bytes: number
}

interface CacheRecord {
  /** 以对象最终的公网 URL / 存储路径作为键 */
  url: string
  blob: Blob
  /** 字节数，淘汰时避免重复读 blob.size */
  size: number
  /** 最后写入/命中时间（毫秒），LRU 依据 */
  at: number
}

let dbPromise: Promise<IDBDatabase | null> | null = null

function openDb(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === 'undefined') return Promise.resolve(null)
  if (dbPromise) return dbPromise
  dbPromise = new Promise<IDBDatabase | null>((resolve) => {
    let req: IDBOpenDBRequest
    try {
      req = indexedDB.open(DB_NAME, DB_VERSION)
    } catch {
      resolve(null)
      return
    }
    req.onupgradeneeded = () => {
      const db = req.result
      if (!db.objectStoreNames.contains(STORE)) {
        const store = db.createObjectStore(STORE, { keyPath: 'url' })
        store.createIndex('at', 'at')
      }
    }
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => resolve(null)
    req.onblocked = () => resolve(null)
  })
  return dbPromise
}

function txDone(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error)
    tx.onabort = () => reject(tx.error)
  })
}

function reqResult<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
}

async function readAll(db: IDBDatabase): Promise<CacheRecord[]> {
  const tx = db.transaction(STORE, 'readonly')
  const records = await reqResult(tx.objectStore(STORE).getAll() as IDBRequest<CacheRecord[]>)
  await txDone(tx).catch(() => undefined)
  return records
}

/** 按 LRU 淘汰，直到总字节数不超过上限。keep 指定的 URL 永不淘汰。 */
async function enforceLimit(db: IDBDatabase, keep?: string): Promise<void> {
  const records = await readAll(db)
  let total = records.reduce((sum, r) => sum + (r.size || 0), 0)
  if (total <= UPLOAD_CACHE_MAX_BYTES) return
  const victims = records
    .filter((r) => r.url !== keep)
    .sort((a, b) => a.at - b.at)
  // 先算出需要淘汰的集合，再合并到一个事务里删除：逐个开事务会串行等待磁盘提交，
  // 淘汰量大时明显变慢。
  const evicted: CacheRecord[] = []
  for (const victim of victims) {
    if (total <= UPLOAD_CACHE_MAX_BYTES) break
    evicted.push(victim)
    total -= victim.size || 0
  }
  if (evicted.length === 0) return
  const tx = db.transaction(STORE, 'readwrite')
  for (const victim of evicted) tx.objectStore(STORE).delete(victim.url)
  await txDone(tx).catch(() => undefined)
}

/**
 * 写入一条 url → Blob 记录。已存在则覆盖并刷新时间戳。
 * 返回是否写入成功（失败静默，不抛出）。
 */
export async function putUploadCache(url: string, blob: Blob): Promise<boolean> {
  if (!url || !blob || blob.size <= 0) return false
  // 单文件超过容量上限就没有缓存意义，直接跳过。
  if (blob.size > UPLOAD_CACHE_MAX_BYTES) return false
  const db = await openDb()
  if (!db) return false
  try {
    const record: CacheRecord = { url, blob, size: blob.size, at: Date.now() }
    const tx = db.transaction(STORE, 'readwrite')
    tx.objectStore(STORE).put(record)
    await txDone(tx)
    await enforceLimit(db, url)
    return true
  } catch {
    return false
  }
}

/** 读取缓存的 Blob；未命中或任何异常返回 null。 */
export async function getUploadCache(url: string): Promise<Blob | null> {
  if (!url) return null
  const db = await openDb()
  if (!db) return null
  try {
    const tx = db.transaction(STORE, 'readonly')
    const record = await reqResult(tx.objectStore(STORE).get(url) as IDBRequest<CacheRecord | undefined>)
    await txDone(tx).catch(() => undefined)
    if (!record?.blob) return null
    // 命中即刷新 LRU 时间戳（失败无所谓）。
    void touch(db, url, record)
    return record.blob
  } catch {
    return null
  }
}

async function touch(db: IDBDatabase, url: string, record: CacheRecord): Promise<void> {
  try {
    const tx = db.transaction(STORE, 'readwrite')
    tx.objectStore(STORE).put({ ...record, at: Date.now() })
    await txDone(tx)
  } catch {
    /* 时间戳刷新失败不影响读取 */
  }
}

/** 删除单个 URL 的缓存。 */
export async function deleteUploadCache(url: string): Promise<void> {
  const db = await openDb()
  if (!db) return
  try {
    const tx = db.transaction(STORE, 'readwrite')
    tx.objectStore(STORE).delete(url)
    await txDone(tx)
  } catch {
    /* 忽略 */
  }
}

/** 清空全部上传缓存。只清库，不撤销已在渲染中的 blob: 地址（由组件卸载时释放）。 */
export async function clearUploadCache(): Promise<void> {
  const db = await openDb()
  if (!db) return
  try {
    const tx = db.transaction(STORE, 'readwrite')
    tx.objectStore(STORE).clear()
    await txDone(tx)
  } catch {
    /* 忽略 */
  }
}

/** 缓存占用统计（条数与字节数）。 */
export async function measureUploadCache(): Promise<UploadCacheStats> {
  const db = await openDb()
  if (!db) return { count: 0, bytes: 0 }
  try {
    const records = await readAll(db)
    return {
      count: records.length,
      bytes: records.reduce((sum, r) => sum + (r.size || 0), 0),
    }
  } catch {
    return { count: 0, bytes: 0 }
  }
}

// ---------------------------------------------------------------------------
// object URL 复用：同一个 url 在多个组件里渲染时共享一个 blob: 地址，
// 用引用计数决定何时 revoke，避免"一个组件卸载把别人的图也弄没了"。
// ---------------------------------------------------------------------------

const objectUrls = new Map<string, string>()
const refCounts = new Map<string, number>()

/**
 * 同步查询：若该 URL 的 blob 地址已经建好（本会话内热数据），直接返回而不查库。
 * 用于渲染首帧就命中，避免先按远端 URL 发一次网络请求。
 */
export function peekCachedObjectURL(url: string): string | null {
  if (!url) return null
  const existing = objectUrls.get(url)
  if (!existing) return null
  refCounts.set(url, (refCounts.get(url) || 0) + 1)
  return existing
}

/**
 * 预热：上传成功后立刻为该 URL 建好 blob 地址（引用计数从 0 开始）。
 * 之后同一会话内的渲染走 peekCachedObjectURL 同步命中，完全不发网络请求。
 */
export function warmCachedObjectURL(url: string, blob: Blob): void {
  if (!url || objectUrls.has(url)) return
  try {
    objectUrls.set(url, URL.createObjectURL(blob))
    refCounts.set(url, 0)
  } catch {
    /* 忽略 */
  }
}

/**
 * 取得该 URL 的可用渲染地址：命中缓存返回 blob: 地址，否则返回 null。
 * 命中时会累加引用计数，用完必须调用 releaseCachedObjectURL。
 */
const pendingAcquires = new Map<string, Promise<Blob | null>>()

export async function acquireCachedObjectURL(url: string): Promise<string | null> {
  if (!url) return null
  const existing = objectUrls.get(url)
  if (existing) {
    refCounts.set(url, (refCounts.get(url) || 0) + 1)
    return existing
  }
  // 同一 URL 的并发首次获取共享一次 IndexedDB 读取：否则会各自 createObjectURL
  // 并互相覆盖 Map/引用计数，卸载一方时误 revoke 另一方仍在用的地址。
  let pending = pendingAcquires.get(url)
  if (!pending) {
    pending = getUploadCache(url).finally(() => {
      pendingAcquires.delete(url)
    })
    pendingAcquires.set(url, pending)
  }
  const blob = await pending
  const existingAfter = objectUrls.get(url)
  if (existingAfter) {
    refCounts.set(url, (refCounts.get(url) || 0) + 1)
    return existingAfter
  }
  if (!blob) return null
  let objectUrl: string
  try {
    objectUrl = URL.createObjectURL(blob)
  } catch {
    return null
  }
  objectUrls.set(url, objectUrl)
  refCounts.set(url, 1)
  return objectUrl
}

/** 释放一次引用；计数归零时 revoke 并移除。 */
export function releaseCachedObjectURL(url: string): void {
  const count = refCounts.get(url)
  if (!count) return
  if (count > 1) {
    refCounts.set(url, count - 1)
    return
  }
  refCounts.delete(url)
  const objectUrl = objectUrls.get(url)
  if (objectUrl) {
    try {
      URL.revokeObjectURL(objectUrl)
    } catch {
      /* 忽略 */
    }
    objectUrls.delete(url)
  }
}

/** 仅供测试/诊断：当前活跃的 blob: 地址数量。 */
export function activeCachedObjectURLCount(): number {
  return objectUrls.size
}

/**
 * 上传成功后的写入入口：把原始 Blob 与该文件最终的 URL 关联起来，
 * 并预热 blob: 地址，使发送端自己这条消息立刻就能零请求渲染。
 * 全程静默，永不抛出（缓存失败不影响上传结果）。
 */
export async function cacheUploadedBlob(url: string, blob: Blob): Promise<void> {
  try {
    const ok = await putUploadCache(url, blob)
    if (ok) warmCachedObjectURL(url, blob)
  } catch {
    /* 忽略 */
  }
}

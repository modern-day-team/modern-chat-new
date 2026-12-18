/**
 * 本地缓存管理：统计静态资源缓存（Cache Storage）与 localStorage 偏好占用，
 * 并提供清空静态缓存的能力。
 *
 * 只清理 Cache Storage。token、语言、主题、布局与插件数据都在 localStorage，
 * 属于偏好/数据而非可再生缓存，清空时保留。
 */

export interface LocalCacheUsage {
  /** Cache Storage 中静态资源的字节数（可清理） */
  cacheBytes: number
  /** localStorage 中偏好与数据的字节数（不会清理） */
  localStorageBytes: number
}

export function formatBytes(n: number): string {
  if (!n) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function cacheSupported(): boolean {
  return typeof caches !== 'undefined'
}

/**
 * 静态缓存字节数。
 *
 * 优先用 `navigator.storage.estimate()`：一次调用就能拿到 origin 总占用，
 * 减去 localStorage 即为 Cache Storage 的近似大小。旧实现遍历每个缓存条目
 * 并 `blob()` 读一遍，缓存多时会让设置页卡住。
 * estimate 不可用时才回退到逐条统计。
 */
async function measureCacheStorage(localStorageBytes: number): Promise<number> {
  if (!cacheSupported()) return 0
  try {
    if (navigator.storage?.estimate) {
      const { usage } = await navigator.storage.estimate()
      if (typeof usage === 'number') {
        return Math.max(0, usage - localStorageBytes)
      }
    }
  } catch {
    /* 隐私模式等场景不可用：走回退 */
  }

  let total = 0
  try {
    for (const name of await caches.keys()) {
      const cache = await caches.open(name)
      for (const req of await cache.keys()) {
        const res = await cache.match(req)
        if (!res) continue
        // 读取克隆体，避免消费掉缓存里的响应体
        total += (await res.clone().blob()).size
      }
    }
  } catch {
    return total
  }
  return total
}

function measureLocalStorage(): number {
  let total = 0
  try {
    for (let i = 0; i < localStorage.length; i += 1) {
      const key = localStorage.key(i)
      if (!key) continue
      total += new Blob([key, localStorage.getItem(key) ?? '']).size
    }
  } catch {
    /* 隐私模式等不可读场景按 0 处理 */
  }
  return total
}

export async function measureLocalCache(): Promise<LocalCacheUsage> {
  const localStorageBytes = measureLocalStorage()
  return {
    cacheBytes: await measureCacheStorage(localStorageBytes),
    localStorageBytes,
  }
}

export async function clearStaticCache(): Promise<void> {
  if (!cacheSupported()) return
  const names = await caches.keys()
  await Promise.all(names.map((name) => caches.delete(name)))
}

/**
 * 端到端加密相关的本地数据：清缓存时必须保留，否则历史消息将永久无法解密。
 * - localStorage: `mc_e2ee_ik`（身份私钥备份指针）与 `mc_e2ee_ck_<convId>`（会话密钥）
 * - IndexedDB: `modernchat-e2ee`（身份密钥库）
 */
const E2EE_LOCALSTORAGE_PREFIXES = ['mc_e2ee_ik', 'mc_e2ee_ck_'] as const
const E2EE_IDB_NAMES = new Set(['modernchat-e2ee'])

function isE2EEKey(key: string): boolean {
  return E2EE_LOCALSTORAGE_PREFIXES.some((p) => key === p || key.startsWith(p))
}

/**
 * 一键清除本机全部可再生的缓存与本地数据，用于「设置页 → 一键清除缓存（含 cookie）」。
 *
 * 清除范围：Cache Storage、localStorage（保留端到端加密密钥）、sessionStorage、
 * IndexedDB（保留 `modernchat-e2ee` 密钥库）、Service Worker 注册、可读的 cookie。
 * 登录 cookie `mc_auth` 是 HttpOnly、JS 删不掉，因此调用方必须先调用 `auth.logout()`
 * 让后端下发过期 Set-Cookie。
 */
export async function clearAllLocalData(): Promise<void> {
  // 1) Cache Storage
  try {
    if (cacheSupported()) {
      const names = await caches.keys()
      await Promise.all(names.map((name) => caches.delete(name)))
    }
  } catch {
    /* 忽略单项失败，继续清理其余部分 */
  }

  // 2) localStorage（保留 E2EE 密钥）
  try {
    const keep: Array<[string, string]> = []
    for (let i = 0; i < localStorage.length; i += 1) {
      const key = localStorage.key(i)
      if (!key || !isE2EEKey(key)) continue
      const value = localStorage.getItem(key)
      if (value !== null) keep.push([key, value])
    }
    localStorage.clear()
    for (const [key, value] of keep) localStorage.setItem(key, value)
  } catch {
    /* 隐私模式等不可写场景忽略 */
  }

  // 3) sessionStorage
  try {
    sessionStorage.clear()
  } catch {
    /* 忽略 */
  }

  // 4) IndexedDB（保留 E2EE 密钥库）
  try {
    const idb = typeof indexedDB !== 'undefined' ? indexedDB : undefined
    const anyIdb = idb as unknown as { databases?: () => Promise<Array<{ name?: string }>> }
    if (anyIdb?.databases) {
      const dbs = await anyIdb.databases()
      await Promise.all(
        dbs
          .map((d) => d?.name)
          .filter((name): name is string => !!name && !E2EE_IDB_NAMES.has(name))
          .map(
            (name) =>
              new Promise<void>((resolve) => {
                const req = indexedDB.deleteDatabase(name)
                req.onsuccess = () => resolve()
                req.onerror = () => resolve()
                req.onblocked = () => resolve()
              }),
          ),
      )
    }
  } catch {
    /* 不支持或不可枚举时忽略 */
  }

  // 5) Service Worker
  try {
    if (navigator.serviceWorker?.getRegistrations) {
      const regs = await navigator.serviceWorker.getRegistrations()
      await Promise.all(regs.map((r) => r.unregister()))
    }
  } catch {
    /* 忽略 */
  }

  // 6) 非 HttpOnly 的 cookie（HttpOnly 的 mc_auth 需后端过期）
  try {
    for (const part of document.cookie.split(';')) {
      const name = part.split('=')[0]?.trim()
      if (!name) continue
      document.cookie = `${name}=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/`
    }
  } catch {
    /* 忽略 */
  }
}

/**
 * IndexedDB 打开的唯一实现。
 *
 * 消息缓存、上传缓存、视频首帧缓存此前各写一份 open / 升级 / 降级代码，三份的
 * 失败处理并不一致：有的在 open 抛错时降级、有的在版本变更时关库重开、有的把
 * 失败结果永久缓存住（一次瞬时失败就让缓存整场失效）。这里统一成：
 *
 * - 环境没有 indexedDB（SSR / 隐私模式）→ 直接 null，调用方按「无缓存」降级；
 * - open 抛错、onerror、onblocked → null，且**不缓存**失败结果，下次调用重试；
 * - onversionchange（另一个标签页升级了库）→ 主动关库并清空缓存，下次重开；
 * - 升级回调由调用方提供，只负责建 store / 索引，不掺业务逻辑。
 *
 * 为什么密钥库（`stores/e2ee.ts`）不接入这里：它的库名与缓存刻意隔离，清空缓存
 * 不能碰密钥；共用「打开器」会让两者共享版本变更的处理路径，得不偿失。
 */

export interface IdbOpenOptions {
  /** 库名。 */
  name: string
  /** 库版本，变更会触发 upgrade。 */
  version: number
  /**
   * 建库 / 升级回调。只在 `onupgradeneeded` 里调用，此时可直接改 store 结构。
   * 已建好的库不会重复调用。
   */
  upgrade: (db: IDBDatabase) => void
}

/** 打开器：同一份 options 共用一个连接，失败后自动重试。 */
export type IdbOpener = () => Promise<IDBDatabase | null>

export function createIdbOpener(opts: IdbOpenOptions): IdbOpener {
  let pending: Promise<IDBDatabase | null> | null = null

  return () => {
    if (pending) return pending

    let settle: (db: IDBDatabase | null) => void = () => {}
    const current = new Promise<IDBDatabase | null>((resolve) => {
      settle = resolve
    })

    let failed = false
    const fail = (): void => {
      failed = true
      settle(null)
    }

    if (typeof indexedDB === 'undefined') {
      fail()
      return current
    }

    let request: IDBOpenDBRequest
    try {
      request = indexedDB.open(opts.name, opts.version)
    } catch {
      fail()
      return current
    }

    request.onupgradeneeded = () => {
      try {
        opts.upgrade(request.result)
      } catch {
        // 建表失败同样按「无缓存」降级，不要让异常冒到业务调用点
      }
    }
    request.onsuccess = () => {
      const db = request.result
      // 已因 onblocked/onerror 降级为 null 后才迟到的成功回调：调用方拿不到这个
      // 连接，立即关闭避免泄漏（旧实现会留下一个没人持有的打开连接）
      if (failed) {
        try {
          db.close()
        } catch {
          /* 已关闭 / 不可关闭：忽略 */
        }
        return
      }
      db.onversionchange = () => {
        db.close()
        if (pending === current) pending = null
      }
      settle(db)
    }
    request.onerror = fail
    request.onblocked = fail

    pending = current
    // 失败结果不缓存：一次失败（例如被其他标签页阻塞）不应该让缓存整场失效
    void current.then((db) => {
      if (!db && pending === current) pending = null
    })
    return current
  }
}
/**
 * 带上限的「条目 → 值」localStorage JSON 缓存。
 *
 * 语音时长、语音波形这类「按 URL 缓存的派生小数据」都是同一套模式：
 *   - 值很小、可以再生（丢了只是多一次请求 / 多一次解码），但不能无限增长；
 *   - 读的时候要容错（JSON 损坏、结构不对、隐私模式直接抛错）；
 *   - 写的时候要静默降级（隐私模式、配额不足都不能影响主流程）。
 * 原先两处各写了一遍这套逻辑，且淘汰策略还不一致（一处先删后写刷新顺序、一处不刷），
 * 这里收成一处，统一为「写入即刷新，超上限淘汰最早写入的条目」。
 *
 * 只做小体积派生数据的缓存：token、主题、布局、插件数据属于用户偏好 / 真实数据，
 * 不走这里，也不会被这里淘汰。
 */

/** 默认条目上限：与语音时长 / 波形缓存原有上限保持一致。 */
export const BOUNDED_CACHE_LIMIT = 200

function storageAvailable(): boolean {
  return typeof localStorage !== 'undefined'
}

interface CachedMap {
  raw: string | null
  map: Record<string, unknown>
}

/**
 * 已解析 map 的内存镜像：localStorage 里的原始串是唯一真源，每次读取先比对原始串，
 * 变了（其它标签页写入 / 测试清空）就重新解析。反复读同一条语音时长/波形时，不必把
 * 整张最多 200 条的 JSON 重新 parse；写入也只改副本，setItem 失败不会污染镜像。
 */
const mapCache = new Map<string, CachedMap>()

/** 内部使用：返回镜像里的 map（调用方不得原地修改），损坏 / 隐私模式一律按空 map。 */
function loadBoundedMap<V>(storageKey: string): Record<string, V> {
  if (!storageKey || !storageAvailable()) return {}
  try {
    const raw = localStorage.getItem(storageKey)
    const cached = mapCache.get(storageKey)
    if (cached && cached.raw === raw) return cached.map as Record<string, V>
    let map: Record<string, unknown> = {}
    if (raw) {
      try {
        const parsed: unknown = JSON.parse(raw)
        if (parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed)) {
          map = parsed as Record<string, unknown>
        }
      } catch {
        map = {}
      }
    }
    mapCache.set(storageKey, { raw, map })
    return map as Record<string, V>
  } catch {
    return {}
  }
}

/**
 * 读出整个 map；JSON 损坏、不是普通对象（null / 数组 / 基础类型）或隐私模式下
 * 一律返回空对象，交给调用方当作「没有缓存」。
 * 返回浅拷贝，避免调用方修改结果时污染内部解析缓存。
 */
export function readBoundedMap<V>(storageKey: string): Record<string, V> {
  if (!storageKey || !storageAvailable()) return {}
  return { ...loadBoundedMap<V>(storageKey) }
}

/**
 * 读单条：不存在或校验不通过都返回 null（视为未命中，交给调用方重新计算）。
 * validate 由调用方给：它负责清洗损坏数据，返回 null 表示这条缓存不可用。
 */
export function readBoundedEntry<T>(
  storageKey: string,
  entry: string,
  validate: (value: unknown) => T | null,
): T | null {
  if (!storageKey || !entry) return null
  const map = loadBoundedMap<unknown>(storageKey)
  if (!Object.prototype.hasOwnProperty.call(map, entry)) return null
  try {
    return validate(map[entry])
  } catch {
    return null
  }
}

/**
 * 写单条：先删后写让本次写入排到末尾（顺序即新旧），再按 limit 淘汰最早写入的条目。
 * 任何失败（隐私模式、配额不足、序列化异常）静默忽略——缓存只是加速手段。
 */
export function writeBoundedEntry<T>(
  storageKey: string,
  entry: string,
  value: T,
  limit: number = BOUNDED_CACHE_LIMIT,
): void {
  if (!storageKey || !entry || !storageAvailable()) return
  try {
    const max = Math.max(1, Math.floor(limit))
    const map: Record<string, T> = { ...loadBoundedMap<T>(storageKey) }
    delete map[entry]
    map[entry] = value
    const keys = Object.keys(map)
    for (let i = 0; i < keys.length - max; i++) {
      const victim = keys[i]
      if (victim !== undefined) delete map[victim]
    }
    const raw = JSON.stringify(map)
    localStorage.setItem(storageKey, raw)
    mapCache.set(storageKey, { raw, map: map as unknown as Record<string, unknown> })
  } catch {
    /* 隐私模式 / 配额不足：忽略 */
  }
}

/** 删除单条（缓存失效或文件被删时用）。任何异常静默忽略。 */
export function removeBoundedEntry(storageKey: string, entry: string): void {
  if (!storageKey || !entry || !storageAvailable()) return
  try {
    const base = loadBoundedMap<unknown>(storageKey)
    if (!Object.prototype.hasOwnProperty.call(base, entry)) return
    const map: Record<string, unknown> = { ...base }
    delete map[entry]
    const raw = JSON.stringify(map)
    localStorage.setItem(storageKey, raw)
    mapCache.set(storageKey, { raw, map })
  } catch {
    /* 忽略 */
  }
}

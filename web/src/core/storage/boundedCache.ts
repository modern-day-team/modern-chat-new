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

/**
 * 读出整个 map；JSON 损坏、不是普通对象（null / 数组 / 基础类型）或隐私模式下
 * 一律返回空对象，交给调用方当作「没有缓存」。
 */
export function readBoundedMap<V>(storageKey: string): Record<string, V> {
  if (!storageKey || !storageAvailable()) return {}
  try {
    const raw = localStorage.getItem(storageKey)
    if (!raw) return {}
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return parsed as Record<string, V>
  } catch {
    return {}
  }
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
  const map = readBoundedMap<unknown>(storageKey)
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
    const map = readBoundedMap<T>(storageKey)
    delete map[entry]
    map[entry] = value
    const keys = Object.keys(map)
    for (let i = 0; i < keys.length - max; i++) {
      const victim = keys[i]
      if (victim !== undefined) delete map[victim]
    }
    localStorage.setItem(storageKey, JSON.stringify(map))
  } catch {
    /* 隐私模式 / 配额不足：忽略 */
  }
}

/** 删除单条（缓存失效或文件被删时用）。任何异常静默忽略。 */
export function removeBoundedEntry(storageKey: string, entry: string): void {
  if (!storageKey || !entry || !storageAvailable()) return
  try {
    const map = readBoundedMap<unknown>(storageKey)
    if (!Object.prototype.hasOwnProperty.call(map, entry)) return
    delete map[entry]
    localStorage.setItem(storageKey, JSON.stringify(map))
  } catch {
    /* 忽略 */
  }
}

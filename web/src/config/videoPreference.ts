/** 自动加载视频的本地偏好。默认关闭，一键重置时也将阈值恢复到这里。 */
export const VIDEO_AUTOLOAD_DEFAULTS = { enabled: false, maxMB: 15 } as const
export const VIDEO_AUTOLOAD_MIN_MB = 1
export const VIDEO_AUTOLOAD_MAX_MB = 1024
export const VIDEO_AUTOLOAD_CONFIRM_MB = 512
/** 沿用站内上传体积口径，按 1 MB = 1,048,576 字节换算。 */
export const MB_BYTES = 1024 * 1024
export const PAGE_MEMORY_LIMIT_BYTES = 2048 * MB_BYTES

export interface VideoAutoLoadPreference {
  enabled: boolean
  maxMB: number
}

/** 输入与加减都用十分之一 MB 的整数刻度，避免 1.2 - 0.1 之类的浮点尾数。 */
export function videoAutoLoadSizeTenths(maxMB: number): number | null {
  const tenths = Math.round(maxMB * 10)
  if (!Number.isSafeInteger(tenths) || Math.abs(tenths - maxMB * 10) > 1e-7) return null
  if (tenths < VIDEO_AUTOLOAD_MIN_MB * 10 || tenths > VIDEO_AUTOLOAD_MAX_MB * 10) return null
  return tenths
}

export function stepVideoAutoLoadSize(maxMB: number, direction: 1 | -1): number {
  const current = videoAutoLoadSizeTenths(maxMB) ?? VIDEO_AUTOLOAD_DEFAULTS.maxMB * 10
  return Math.min(VIDEO_AUTOLOAD_MAX_MB * 10, Math.max(VIDEO_AUTOLOAD_MIN_MB * 10, current + direction)) / 10
}

export function normalizeVideoAutoLoad(value: unknown): VideoAutoLoadPreference {
  const raw = value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  const maxMB = raw.maxMB
  return {
    enabled: raw.enabled === true,
    maxMB:
      typeof maxMB === 'number' &&
      Number.isFinite(maxMB) &&
      maxMB >= VIDEO_AUTOLOAD_MIN_MB &&
      maxMB <= VIDEO_AUTOLOAD_MAX_MB &&
      videoAutoLoadSizeTenths(maxMB) !== null
        ? maxMB
        : VIDEO_AUTOLOAD_DEFAULTS.maxMB,
  }
}

/** 页面已经打开时变更阈值，不改写一次公开历史数据的大小，只调整尚未自动加载的视频。 */
export function exceedsAutoLoadLimit(
  preference: VideoAutoLoadPreference,
  size: number | null | undefined,
): boolean {
  return (
    !preference.enabled ||
    size == null ||
    !Number.isFinite(size) ||
    size <= 0 ||
    size > preference.maxMB * MB_BYTES
  )
}

/** 只在用户真正改动阈值或开启自动加载时，为超过 512 MB 的保存二次确认。 */
export function requiresVideoAutoLoadConfirmation(
  next: VideoAutoLoadPreference,
  saved: VideoAutoLoadPreference,
): boolean {
  return (
    next.maxMB > VIDEO_AUTOLOAD_CONFIRM_MB &&
    (next.maxMB !== saved.maxMB || (next.enabled && !saved.enabled))
  )
}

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
      (Number.isInteger(maxMB) || (maxMB * 10) % 1 === 0)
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

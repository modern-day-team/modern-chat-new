import {
  PAGE_MEMORY_LIMIT_BYTES,
  VIDEO_AUTOLOAD_DEFAULTS,
} from '@/config/videoPreference'

/** 这是本页 JS 堆上限告警，不是任务管理器的进程/整机内存监控。 */
export interface PageMemoryReading {
  used: number
  limit: number
}

const MEMORY_SAMPLE_MS = 5_000
// 本页最后保存在标签页级，后台标签页刷新后仍可提示；不写入跨标签页的偏好或登录态。
export const VIDEO_MEMORY_WARNING_KEY = 'mc_video_memory_warning'
export const TAB_ID_KEY = 'mc_video_memory_tab'

function newTabID(): string {
  try {
    const prior = sessionStorage.getItem(TAB_ID_KEY)
    if (prior) return prior
    const id =
      typeof crypto.randomUUID === 'function'
        ? crypto.randomUUID()
        : Date.now().toString(36) + Math.random().toString(36).slice(2)
    sessionStorage.setItem(TAB_ID_KEY, id)
    return id
  } catch {
    return Date.now().toString(36) + Math.random().toString(36).slice(2)
  }
}

export function readPageMemory(): PageMemoryReading | null {
  const memory = (
    performance as Performance & {
      memory?: { usedJSHeapSize?: number; jsHeapSizeLimit?: number }
    }
  ).memory
  const used = memory?.usedJSHeapSize
  const limit = memory?.jsHeapSizeLimit
  if (typeof used !== 'number' || !Number.isFinite(used) || used < 0) return null
  if (typeof limit !== 'number' || !Number.isFinite(limit) || limit <= 0) return null
  return { used, limit }
}

/** 2 GB 为硬线；实际堆更小时留出 15% 余量，避免等到 OOM 已经发生才采样。 */
export function isPageMemoryExceeded(reading: PageMemoryReading | null): boolean {
  if (reading === null) return false
  const { used, limit } = reading
  return used >= Math.min(PAGE_MEMORY_LIMIT_BYTES, Math.floor(limit * 0.85))
}

export function readVideoMemoryWarning(tab: string | null): string | null {
  if (!tab) return null
  try {
    const raw = sessionStorage.getItem(VIDEO_MEMORY_WARNING_KEY)
    if (!raw) return null
    const notice = JSON.parse(raw) as { tab?: unknown; createdAt?: unknown; maxMB?: unknown }
    if (notice.tab !== tab || typeof notice.createdAt !== 'number' || Date.now() - notice.createdAt > 60_000) {
      sessionStorage.removeItem(VIDEO_MEMORY_WARNING_KEY)
      return null
    }
    if (notice.maxMB !== VIDEO_AUTOLOAD_DEFAULTS.maxMB) return null
    return String(notice.maxMB)
  } catch {
    return null
  }
}

export function clearVideoMemoryWarning(): void {
  try {
    sessionStorage.removeItem(VIDEO_MEMORY_WARNING_KEY)
  } catch {
    // 禁用 sessionStorage 不影响继续使用页面。
  }
}

export interface VideoMemoryGuardOptions {
  recover: () => boolean
  /** 自动加载关闭且阈值已是默认值时，没有可恢复的设置，避免刷新循环。 */
  needsRecovery: () => boolean
  persistWarning: (tab: string, maxMB: number) => boolean
  reload: () => void
  memory?: () => PageMemoryReading | null
}

export function startVideoMemoryGuard(options: VideoMemoryGuardOptions): () => void {
  const tab = newTabID()
  const memory = options.memory ?? readPageMemory
  let timer: ReturnType<typeof setTimeout> | undefined
  let stopped = false
  let recovering = false

  function schedule(delay: number) {
    if (stopped || document.visibilityState !== 'visible') return
    clearTimeout(timer)
    timer = setTimeout(check, delay)
  }

  function check() {
    timer = undefined
    if (stopped) return
    if (document.visibilityState !== 'visible') return
    const reading = memory()
    if (!isPageMemoryExceeded(reading)) {
      recovering = false
      schedule(MEMORY_SAMPLE_MS)
      return
    }
    if (!recovering && !options.needsRecovery()) {
      schedule(MEMORY_SAMPLE_MS)
      return
    }
    recovering = true
    const saved = options.recover()
    const warned = options.persistWarning(tab, VIDEO_AUTOLOAD_DEFAULTS.maxMB)
    // 任一失败会在恢复后再检查并重试；禁止静默跳过刷新或继续加载。
    if (saved && warned) {
      stopped = true
      options.reload()
      return
    }
    // 恢复或暂存失败时继续保留本轮恢复状态并重试，不静默跳过。
    schedule(MEMORY_SAMPLE_MS)
  }

  function onVisibilityChange() {
    if (document.visibilityState !== 'visible') {
      clearTimeout(timer)
      timer = undefined
    } else {
      schedule(0)
    }
  }

  document.addEventListener('visibilitychange', onVisibilityChange)
  schedule(MEMORY_SAMPLE_MS)
  return () => {
    stopped = true
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
}

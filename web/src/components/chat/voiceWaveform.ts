/**
 * 语音消息波形：把解码后的 PCM 采样压成固定根数的峰值柱，并按 URL 缓存。
 *
 * 为什么不在渲染时自动解码：
 *   - 语音沿用 `preload="none"` + 首次点击才加载，历史消息零媒体请求；
 *     波形需要整段音频字节才能算，只能等用户首次播放/拖动时再取；
 *   - 解码结果只有 24 个 0–100 的整数，写进 localStorage 后重进会话可直接出图，
 *     既不用再发请求、也不用再碰 AudioContext。
 *
 * 纯逻辑（峰值提取 / 重采样 / 缓存）与浏览器 API（fetch / AudioContext）分开写，
 * 便于单测覆盖；浏览器不可用时由调用方退化成等高占位柱，不影响播放与 seek。
 */

/** 波形柱数：气泡宽度 148–236px，24 根在窄气泡里仍能看清间隙。 */
export const WAVEFORM_BARS = 24

/** localStorage 键：与 `mc_voice_duration` 分开，互不挤占。 */
export const WAVEFORM_CACHE_KEY = 'mc_voice_waveform'

/** 波形缓存条数上限，超出按最早写入淘汰（与时长缓存同口径）。 */
export const WAVEFORM_CACHE_LIMIT = 200

/** 柱高百分比：静音段也留 12% 的底，视觉上仍是一根完整的波形。 */
export function peakHeightPercent(value: number): number {
  const v = Number.isFinite(value) ? Math.min(100, Math.max(0, value)) : 0
  return Math.round(12 + (v / 100) * 88)
}

/**
 * 多声道 PCM → 每桶取绝对值峰值，再按全局峰值归一化到 0–100 的整数。
 * 桶内逐样本扫描而不是抽样：60 秒 48kHz 也只有不到 300 万次绝对值比较，
 * 一次解码几百毫秒内结束，抽样反而可能漏掉短促的爆破音。
 */
export function extractPeaks(channels: Float32Array[], barCount = WAVEFORM_BARS): number[] {
  const count = Math.max(1, Math.floor(barCount))
  const length = channels.reduce((max, ch) => Math.max(max, ch?.length ?? 0), 0)
  const peaks = Array.from({ length: count }, (): number => 0)
  if (length <= 0) return peaks

  const bucketSize = length / count
  let maxPeak = 0
  for (let i = 0; i < count; i++) {
    const start = Math.floor(i * bucketSize)
    const end = Math.max(start + 1, Math.min(length, Math.floor((i + 1) * bucketSize)))
    let peak = 0
    for (const ch of channels) {
      if (!ch || ch.length === 0) continue
      const chEnd = Math.min(end, ch.length)
      for (let j = start; j < chEnd; j++) {
        const v = Math.abs(ch[j] ?? 0)
        if (v > peak) peak = v
      }
    }
    peaks[i] = peak
    if (peak > maxPeak) maxPeak = peak
  }

  if (maxPeak <= 0) return peaks
  return peaks.map((p) => Math.round((p / maxPeak) * 100))
}

/** 把任意长度的峰值数组重采样到目标柱数（缓存版本/柱数变化时兜底）。 */
export function resamplePeaks(values: number[], count = WAVEFORM_BARS): number[] {
  const n = Math.max(1, Math.floor(count))
  if (values.length === 0) return Array.from({ length: n }, (): number => 0)
  if (values.length === n) return values.slice()
  const out = Array.from({ length: n }, (): number => 0)
  for (let i = 0; i < n; i++) {
    const start = Math.floor((i * values.length) / n)
    const end = Math.max(start + 1, Math.floor(((i + 1) * values.length) / n))
    let max = 0
    for (let j = start; j < end && j < values.length; j++) {
      const v = values[j] ?? 0
      if (v > max) max = v
    }
    out[i] = max
  }
  return out
}

function readCacheMap(): Record<string, number[]> {
  try {
    if (typeof localStorage === 'undefined') return {}
    const raw = localStorage.getItem(WAVEFORM_CACHE_KEY)
    if (!raw) return {}
    const parsed: unknown = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, number[]>) : {}
  } catch {
    return {}
  }
}

/** 读缓存；数据损坏（非数组 / 非数字）时返回 null，交给重新解码。 */
export function readCachedWaveform(key: string): number[] | null {
  if (!key) return null
  const raw = readCacheMap()[key]
  if (!Array.isArray(raw) || raw.length === 0) return null
  const peaks = raw
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
    .map((v) => Math.min(100, Math.max(0, Math.round(v))))
  return peaks.length ? resamplePeaks(peaks) : null
}

/** 写缓存；隐私模式 / 配额不足时静默忽略，不影响播放。 */
export function writeCachedWaveform(key: string, peaks: number[]): void {
  if (!key || peaks.length === 0) return
  try {
    if (typeof localStorage === 'undefined') return
    // 对象键按插入顺序遍历：先删再写，本次写入的条目总在最末，淘汰最早的即可。
    const map = readCacheMap()
    delete map[key]
    map[key] = peaks.map((v) => Math.min(100, Math.max(0, Math.round(v))))
    const keys = Object.keys(map)
    for (let i = 0; i < keys.length - WAVEFORM_CACHE_LIMIT; i++) {
      const victim = keys[i]
      if (victim !== undefined) delete map[victim]
    }
    localStorage.setItem(WAVEFORM_CACHE_KEY, JSON.stringify(map))
  } catch {
    /* 隐私模式忽略 */
  }
}

interface AudioBufferLike {
  numberOfChannels: number
  getChannelData(channel: number): Float32Array
}

interface AudioContextLike {
  decodeAudioData(data: ArrayBuffer): Promise<AudioBufferLike>
  close?: () => Promise<void> | void
}

type AudioContextCtor = new () => AudioContextLike

function createAudioContext(): AudioContextLike | null {
  if (typeof window === 'undefined') return null
  const w = window as unknown as {
    AudioContext?: AudioContextCtor
    webkitAudioContext?: AudioContextCtor
  }
  const Ctor = w.AudioContext ?? w.webkitAudioContext
  if (!Ctor) return null
  try {
    return new Ctor()
  } catch {
    return null
  }
}

/** 字节 → 峰值；AudioContext 用完立即关闭，避免占住浏览器的上下文配额。 */
export async function decodeWaveformBytes(bytes: ArrayBuffer): Promise<number[]> {
  const ctx = createAudioContext()
  if (!ctx) throw new Error('AudioContext unavailable')
  try {
    const buffer = await ctx.decodeAudioData(bytes)
    const channels: Float32Array[] = []
    for (let i = 0; i < buffer.numberOfChannels; i++) channels.push(buffer.getChannelData(i))
    return extractPeaks(channels)
  } finally {
    void Promise.resolve(ctx.close?.()).catch(() => undefined)
  }
}

async function fetchWaveformBytes(src: string): Promise<ArrayBuffer> {
  // 同源 /uploads 依赖 HttpOnly cookie 鉴权，fetch 默认 same-origin 会带上；
  // 跨域 CDN 若未开 CORS 会失败，调用方退化为占位波形。
  const res = await fetch(src, { credentials: 'same-origin' })
  if (!res.ok) throw new Error(`waveform fetch failed: ${res.status}`)
  return res.arrayBuffer()
}

/** 同一 URL 的并发解码共享一次请求（例如快速连点两次播放）。 */
const inFlight = new Map<string, Promise<number[]>>()

/**
 * 按需加载波形：命中缓存直接返回，否则 fetch → decode → 写缓存。
 * 失败时不写缓存，下次播放还可以重试。
 */
export function loadWaveform(src: string, cacheKey: string): Promise<number[]> {
  const cached = readCachedWaveform(cacheKey)
  if (cached) return Promise.resolve(cached)
  if (!src) return Promise.reject(new Error('empty audio src'))
  const pending = inFlight.get(cacheKey)
  if (pending) return pending

  const task = fetchWaveformBytes(src)
    .then(decodeWaveformBytes)
    .then((peaks) => {
      writeCachedWaveform(cacheKey, peaks)
      return peaks
    })
    .finally(() => {
      inFlight.delete(cacheKey)
    })
  inFlight.set(cacheKey, task)
  return task
}

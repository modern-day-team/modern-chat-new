// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  WAVEFORM_BARS,
  WAVEFORM_CACHE_KEY,
  WAVEFORM_CACHE_LIMIT,
  decodeWaveformBytes,
  extractPeaks,
  loadWaveform,
  peakHeightPercent,
  readCachedWaveform,
  resamplePeaks,
  writeCachedWaveform,
} from './voiceWaveform'

describe('语音波形纯逻辑', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('峰值提取按桶取绝对值最大值并归一化到 0–100', () => {
    const ch = new Float32Array([0, -0.5, 0.25, 0, 0, 0, 0, -1])
    const peaks = extractPeaks([ch], 4)
    expect(peaks).toEqual([50, 25, 0, 100])
  })

  it('多声道取各声道最大峰值，全静音返回全 0', () => {
    const left = new Float32Array([0.2, 0])
    const right = new Float32Array([0.1, 0.8])
    expect(extractPeaks([left, right], 2)).toEqual([25, 100])
    expect(extractPeaks([new Float32Array([0, 0, 0])], 3)).toEqual([0, 0, 0])
  })

  it('空输入或空声道不抛错', () => {
    expect(extractPeaks([], WAVEFORM_BARS)).toHaveLength(WAVEFORM_BARS)
    expect(extractPeaks([new Float32Array(0)], 2)).toEqual([0, 0])
  })

  it('重采样保持柱数并取区间最大值', () => {
    expect(resamplePeaks([10, 90, 30, 60], 2)).toEqual([90, 60])
    expect(resamplePeaks([], 3)).toEqual([0, 0, 0])
    const same = [1, 2, 3]
    expect(resamplePeaks(same, 3)).toEqual(same)
  })

  it('柱高百分比限制在 12–100', () => {
    expect(peakHeightPercent(0)).toBe(12)
    expect(peakHeightPercent(100)).toBe(100)
    expect(peakHeightPercent(150)).toBe(100)
    expect(peakHeightPercent(-20)).toBe(12)
    expect(peakHeightPercent(Number.NaN)).toBe(12)
  })

  it('波形缓存可读写并清洗损坏数据', () => {
    const full = Array.from({ length: WAVEFORM_BARS }, (_, i) => (i * 4) % 101)
    writeCachedWaveform('/uploads/a.webm', full)
    expect(readCachedWaveform('/uploads/a.webm')).toEqual(full)
    expect(readCachedWaveform('/uploads/missing.webm')).toBeNull()

    localStorage.setItem(WAVEFORM_CACHE_KEY, JSON.stringify({ '/uploads/bad.webm': ['x', 200, -5, null] }))
    const cleaned = readCachedWaveform('/uploads/bad.webm')
    expect(cleaned).toHaveLength(WAVEFORM_BARS)
    expect(cleaned?.[0]).toBe(100)
    expect(cleaned?.[WAVEFORM_BARS - 1]).toBe(0)

    localStorage.setItem(WAVEFORM_CACHE_KEY, 'not-json')
    expect(readCachedWaveform('/uploads/a.webm')).toBeNull()
  })

  it('缓存超过上限时淘汰旧条目且保留本次写入', () => {
    for (let i = 0; i < WAVEFORM_CACHE_LIMIT; i++) {
      writeCachedWaveform(`/uploads/v-${i}.webm`, [i % 100])
    }
    writeCachedWaveform('/uploads/newest.webm', [42])
    const raw = JSON.parse(localStorage.getItem(WAVEFORM_CACHE_KEY) ?? '{}') as Record<string, number[]>
    expect(Object.keys(raw).length).toBeLessThanOrEqual(WAVEFORM_CACHE_LIMIT)
    expect(raw['/uploads/newest.webm']).toEqual([42])
  })

  it('decodeWaveformBytes 用 AudioContext 解码并关闭上下文', async () => {
    const close = vi.fn()
    const decodeAudioData = vi.fn(async () => ({
      numberOfChannels: 1,
      getChannelData: () => new Float32Array([0, 1, 0, 0.5]),
    }))
    class FakeAudioContext {
      decodeAudioData = decodeAudioData
      close = close
    }
    vi.stubGlobal('AudioContext', FakeAudioContext)

    const peaks = await decodeWaveformBytes(new ArrayBuffer(8))
    expect(peaks).toHaveLength(WAVEFORM_BARS)
    expect(Math.max(...peaks)).toBe(100)
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('decodeWaveformBytes 在无 AudioContext 时拒绝', async () => {
    vi.stubGlobal('AudioContext', undefined)
    vi.stubGlobal('webkitAudioContext', undefined)
    await expect(decodeWaveformBytes(new ArrayBuffer(8))).rejects.toThrow('AudioContext unavailable')
  })

  it('loadWaveform 命中缓存不发请求，未命中时 fetch 解码并写缓存', async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      arrayBuffer: async () => new ArrayBuffer(8),
    }))
    vi.stubGlobal('fetch', fetchMock)
    class FakeAudioContext {
      async decodeAudioData() {
        return { numberOfChannels: 1, getChannelData: () => new Float32Array([0.5, 1]) }
      }
      close() {}
    }
    vi.stubGlobal('AudioContext', FakeAudioContext)

    const cachedBars = Array.from({ length: WAVEFORM_BARS }, (_, i) => (i % 2 ? 20 : 10))
    writeCachedWaveform('/uploads/cached.webm', cachedBars)
    expect(await loadWaveform('/uploads/cached.webm', '/uploads/cached.webm')).toEqual(cachedBars)
    expect(fetchMock).not.toHaveBeenCalled()

    const peaks = await loadWaveform('/uploads/remote.webm', '/uploads/remote.webm')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith('/uploads/remote.webm', { credentials: 'same-origin' })
    expect(peaks).toHaveLength(WAVEFORM_BARS)
    expect(readCachedWaveform('/uploads/remote.webm')).toEqual(peaks)
  })

  it('loadWaveform 并发请求共享一次 fetch，失败不写缓存', async () => {
    const fetchMock = vi.fn(async () => ({ ok: false, status: 404 }))
    vi.stubGlobal('fetch', fetchMock)

    const [a, b] = await Promise.allSettled([
      loadWaveform('/uploads/fail.webm', '/uploads/fail.webm'),
      loadWaveform('/uploads/fail.webm', '/uploads/fail.webm'),
    ])
    expect(a.status).toBe('rejected')
    expect(b.status).toBe('rejected')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(readCachedWaveform('/uploads/fail.webm')).toBeNull()
  })
})

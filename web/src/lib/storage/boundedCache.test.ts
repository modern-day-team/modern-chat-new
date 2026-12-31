// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  BOUNDED_CACHE_LIMIT,
  readBoundedEntry,
  readBoundedMap,
  removeBoundedEntry,
  writeBoundedEntry,
} from './boundedCache'

// boundedCache：语音时长 / 波形这类「按 URL 缓存的派生小数据」共用的本地缓存。
// 覆盖：读写往返、写入刷新顺序、超上限淘汰最旧、损坏数据降级、隐私模式静默忽略。

const KEY = 'mc_test_bounded_cache'

describe('boundedCache', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  const pass = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)

  it('未写入、空键、损坏的 JSON 与非对象结构都按未命中处理', () => {
    expect(readBoundedEntry(KEY, 'missing', pass)).toBeNull()
    expect(readBoundedMap(KEY)).toEqual({})

    localStorage.setItem(KEY, 'not-json')
    expect(readBoundedMap(KEY)).toEqual({})
    expect(readBoundedEntry(KEY, 'any', pass)).toBeNull()

    for (const bad of ['null', '[]', '"str"', '42']) {
      localStorage.setItem(KEY, bad)
      expect(readBoundedMap(KEY)).toEqual({})
    }
    // 空 entry 直接未命中，不读存储
    writeBoundedEntry(KEY, 'a', 1)
    expect(readBoundedEntry(KEY, '', pass)).toBeNull()
  })

  it('写入后可读回，值由 validate 校验清洗', () => {
    writeBoundedEntry(KEY, '/uploads/a.webm', 3.5)
    expect(readBoundedEntry(KEY, '/uploads/a.webm', pass)).toBe(3.5)
    // validate 认为不可用的旧数据 → 未命中（交给调用方重新计算）
    expect(readBoundedEntry(KEY, '/uploads/a.webm', () => null)).toBeNull()
    // 其它条目互不影响
    expect(readBoundedEntry(KEY, '/uploads/b.webm', pass)).toBeNull()
  })

  it('重复写入同一条不产生重复项，并把该条刷新到末尾', () => {
    writeBoundedEntry(KEY, 'a', 1)
    writeBoundedEntry(KEY, 'b', 2)
    writeBoundedEntry(KEY, 'a', 3) // 覆盖写 → a 排到 b 之后
    const map = readBoundedMap<number>(KEY)
    expect(Object.keys(map)).toEqual(['b', 'a'])
    expect(map['a']).toBe(3)
  })

  it('超过上限时淘汰最早写入的条目，保留本次写入', () => {
    for (let i = 0; i < 3; i++) writeBoundedEntry(KEY, `k${i}`, i, 3)
    writeBoundedEntry(KEY, 'newest', 99, 3)
    const map = readBoundedMap<number>(KEY)
    expect(Object.keys(map)).toEqual(['k1', 'k2', 'newest'])
    expect(map['newest']).toBe(99)
  })

  it('默认上限为 BOUNDED_CACHE_LIMIT，且 limit 小于 1 时按 1 处理', () => {
    for (let i = 0; i < BOUNDED_CACHE_LIMIT + 5; i++) writeBoundedEntry(KEY, `v${i}`, i)
    const keys = Object.keys(readBoundedMap<number>(KEY))
    expect(keys).toHaveLength(BOUNDED_CACHE_LIMIT)
    expect(keys[0]).toBe('v5')

    writeBoundedEntry('mc_test_limit_one', 'a', 1, 0)
    writeBoundedEntry('mc_test_limit_one', 'b', 2, 0)
    expect(readBoundedMap<number>('mc_test_limit_one')).toEqual({ b: 2 })
  })

  it('removeBoundedEntry 只删指定条目，不存在时也不改写存储', () => {
    writeBoundedEntry(KEY, 'a', 1)
    writeBoundedEntry(KEY, 'b', 2)
    removeBoundedEntry(KEY, 'a')
    expect(readBoundedMap<number>(KEY)).toEqual({ b: 2 })
    removeBoundedEntry(KEY, 'missing')
    expect(readBoundedMap<number>(KEY)).toEqual({ b: 2 })
  })

  it('隐私模式（setItem 抛错）写入静默忽略，读取照常返回已有内容', () => {
    writeBoundedEntry(KEY, 'a', 1)
    // 直接打在 localStorage 实例上：happy-dom 的实现不走 Storage.prototype
    const setItemSpy = vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
      throw new Error('QuotaExceededError')
    })
    try {
      expect(() => writeBoundedEntry(KEY, 'b', 2)).not.toThrow()
      expect(() => removeBoundedEntry(KEY, 'a')).not.toThrow()
    } finally {
      setItemSpy.mockRestore()
    }
    expect(readBoundedEntry(KEY, 'a', pass)).toBe(1)
  })

  it('getItem 抛错时按未命中处理', () => {
    const getItemSpy = vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
      throw new Error('SecurityError')
    })
    try {
      expect(readBoundedMap(KEY)).toEqual({})
      expect(readBoundedEntry(KEY, 'a', pass)).toBeNull()
    } finally {
      getItemSpy.mockRestore()
    }
  })

  it('外部直接改写 localStorage 后，读取与后续写入都能感知最新存储', () => {
    writeBoundedEntry(KEY, 'a', 1)
    expect(readBoundedEntry(KEY, 'a', pass)).toBe(1)

    // 模拟其它标签页写入：内存镜像必须按原始串失效，不能返回旧值
    localStorage.setItem(KEY, JSON.stringify({ b: 2 }))
    expect(readBoundedEntry(KEY, 'a', pass)).toBeNull()
    expect(readBoundedEntry(KEY, 'b', pass)).toBe(2)

    // 写入基于最新存储合并，外部条目不能丢
    writeBoundedEntry(KEY, 'c', 3)
    expect(readBoundedMap<number>(KEY)).toEqual({ b: 2, c: 3 })
  })

  it('readBoundedMap 返回浅拷贝，调用方修改不影响缓存', () => {
    writeBoundedEntry(KEY, 'a', 1)
    const map = readBoundedMap<number>(KEY)
    map['a'] = 99
    delete map['a']
    expect(readBoundedEntry(KEY, 'a', pass)).toBe(1)
  })
})

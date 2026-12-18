// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import {
  MB_BYTES,
  VIDEO_AUTOLOAD_DEFAULTS,
  exceedsAutoLoadLimit,
  normalizeVideoAutoLoad,
  requiresVideoAutoLoadConfirmation,
  stepVideoAutoLoadSize,
} from './videoPreference'
import { VIDEO_AUTOLOAD_KEY, usePrefsStore } from '@/stores/prefs'

vi.mock('@/i18n', () => ({ currentLang: () => 'zh-CN', setLang: vi.fn() }))

describe('自动加载视频偏好', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it.each([0, -1, 15.55, 1025, NaN, Infinity])('拒绝非法阈值 %s 并回到默认 15', (maxMB) => {
    expect(normalizeVideoAutoLoad({ enabled: true, maxMB })).toEqual({ enabled: true, maxMB: 15 })
  })

  it.each([1, 15, 15.5, 512, 513, 777.5, 1024])('允许 1–1024 范围内的阈值 %s（精度至 0.1 MB）', (maxMB) => {
    expect(normalizeVideoAutoLoad({ enabled: false, maxMB })).toEqual({ enabled: false, maxMB })
  })

  it.each([null, 'not-json', '{"enabled":"yes","maxMB":-6}', '[]', '{}'])('首次访问或损坏的持久值默认关闭且 15 MB', (raw) => {
    if (raw !== null) localStorage.setItem(VIDEO_AUTOLOAD_KEY, raw)
    expect(usePrefsStore().videoAutoLoad).toEqual(VIDEO_AUTOLOAD_DEFAULTS)
  })

  it('保存并跨实例读取阈值和开关；关闭加载仍保留已保存的阈值', () => {
    const prefs = usePrefsStore()
    expect(prefs.setVideoAutoLoad({ enabled: true, maxMB: 777.5 })).toBe(true)
    expect(prefs.videoAutoLoad).toEqual({ enabled: true, maxMB: 777.5 })
    expect(usePrefsStore().videoAutoLoad).toEqual({ enabled: true, maxMB: 777.5 })
    expect(prefs.setVideoAutoLoad({ enabled: false })).toBe(true)
    expect(usePrefsStore().videoAutoLoad).toEqual({ enabled: false, maxMB: 777.5 })
    expect(prefs.setVideoAutoLoad({ maxMB: 2048 })).toBe(false)
    expect(prefs.videoAutoLoad).toEqual({ enabled: false, maxMB: 777.5 })
    expect(usePrefsStore().videoAutoLoad).toEqual({ enabled: false, maxMB: 777.5 })
  })

  it('写入失败回滚内存设置', () => {
    const prefs = usePrefsStore()
    expect(prefs.setVideoAutoLoad({ enabled: true, maxMB: 800 })).toBe(true)
    const prior = localStorage.getItem(VIDEO_AUTOLOAD_KEY)
    vi.spyOn(localStorage, 'setItem').mockImplementationOnce(() => {
      throw new DOMException('QuotaExceededError', 'QuotaExceededError')
    })
    expect(prefs.setVideoAutoLoad({ enabled: false, maxMB: 15 })).toBe(false)
    expect(prefs.videoAutoLoad).toEqual({ enabled: true, maxMB: 800 })
    expect(localStorage.getItem(VIDEO_AUTOLOAD_KEY)).toBe(prior)
    vi.restoreAllMocks()
  })

  it('重置仅恢复自动加载默认值，不覆盖其他偏好', () => {
    localStorage.setItem('mc_theme', 'dark')
    const prefs = usePrefsStore()
    prefs.setVideoAutoLoad({ enabled: true, maxMB: 1024 })
    expect(prefs.resetVideoAutoLoad()).toBe(true)
    expect(prefs.videoAutoLoad).toEqual({ enabled: false, maxMB: 15 })
    expect(localStorage.getItem('mc_theme')).toBe('dark')
  })

  it.each([
    [false, 15, 1, true],
    [false, 15, null, true],
    [true, 15, 15 * MB_BYTES, false],
    [true, 15, 15 * MB_BYTES + 1, true],
    [true, 1024, 1024 * MB_BYTES, false],
    [true, 1024, 1024 * MB_BYTES + 1, true],
    [true, 15, undefined, true],
    [true, 15, NaN, true],
  ])('关闭=%s，上限=%s MB，实际=%s 字节 → 跳过=%s', (enabled, maxMB, size, skipped) => {
    expect(exceedsAutoLoadLimit({ enabled, maxMB }, size)).toBe(skipped)
  })

  it.each([
    [{ enabled: true, maxMB: 513 }, { enabled: true, maxMB: 512 }, true],
    [{ enabled: true, maxMB: 512 }, { enabled: true, maxMB: 600 }, false],
    [{ enabled: true, maxMB: 700 }, { enabled: false, maxMB: 700 }, true],
    [{ enabled: false, maxMB: 700 }, { enabled: true, maxMB: 700 }, false],
    [{ enabled: true, maxMB: 600 }, { enabled: true, maxMB: 600 }, false],
  ])('超过 512 MB 的保存确认边界：%o', (next, saved, expected) => {
    expect(requiresVideoAutoLoadConfirmation(next, saved)).toBe(expected)
  })

  it.each([
    [1, 1.1],
    [1.1, 1.2],
    [1.2, 1.3],
    [15.5, 15.6],
    [100.1, 100.2],
    [1.9, 2],
  ])('加减以 0.1 MB 为单位且不会生成非法中间值：%s → %s', (before, expected) => {
    expect(stepVideoAutoLoadSize(before, 1)).toBe(expected)
    expect(normalizeVideoAutoLoad({ enabled: true, maxMB: expected }).maxMB).toBe(expected)
  })

  it.each([
    [1, 1],
    [1.1, 1],
    [1.2, 1.1],
    [15.5, 15.4],
    [1024, 1023.9],
    [513, 512.9],
  ])('减号不会越界或丢掉原有小数：%s → %s', (before, expected) => {
    expect(stepVideoAutoLoadSize(before, -1)).toBe(expected)
    expect(normalizeVideoAutoLoad({ enabled: true, maxMB: expected }).maxMB).toBe(expected)
  })

  it('加号不会越过 1024 MB', () => {
    expect(stepVideoAutoLoadSize(1024, 1)).toBe(1024)
    expect(stepVideoAutoLoadSize(1024, -1)).toBe(1023.9)
  })
})

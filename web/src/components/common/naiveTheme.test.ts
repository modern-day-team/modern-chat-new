import { describe, expect, it } from 'vitest'

import { naiveLocale, naiveTheme, naiveThemeOverrides } from './naiveTheme'

describe('naiveTheme 主题与语言映射', () => {
  it('按语言返回 Naive UI 中文 / 英文语言包', () => {
    expect(naiveLocale('zh-CN').locale.name).toBe('zh-CN')
    expect(naiveLocale('zh-CN').dateLocale.name).toBe('zh-CN')
    expect(naiveLocale('en-US').locale.name).toBe('en-US')
    expect(naiveLocale('en-US').dateLocale.name).toBe('en-US')
  })

  it('亮色不启用 darkTheme，暗色启用', () => {
    expect(naiveTheme('light')).toBeNull()
    expect(naiveTheme('dark')).toBeTruthy()
  })

  it('主题覆盖与 --td-* 令牌色板同源', () => {
    const light = naiveThemeOverrides('light').common
    const dark = naiveThemeOverrides('dark').common
    expect(light?.primaryColor).toBe('#0052d9')
    expect(dark?.primaryColor).toBe('#4582e6')
    expect(light?.bodyColor).toBe('#eee')
    expect(dark?.bodyColor).toBe('#181818')
    expect(light?.fontSize).toBe('13px')
    expect(dark?.fontSize).toBe('13px')
    expect(light?.borderRadius).toBe('10px')
  })
})

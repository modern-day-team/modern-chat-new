import { describe, expect, it } from 'vitest'

import { safeRedirect } from './safeRedirect'

describe('safeRedirect', () => {
  it('接受站内路径并保留查询与片段', () => {
    expect(safeRedirect('/chat?panel=plugins#top')).toBe('/chat?panel=plugins#top')
  })

  it('拒绝协议相对 URL 与绝对 URL', () => {
    expect(safeRedirect('//evil.com/path')).toBe('/chat')
    expect(safeRedirect('https://evil.com/path')).toBe('/chat')
  })

  it('拒绝反斜线变体与非字符串', () => {
    expect(safeRedirect('/\\evil.com')).toBe('/chat')
    expect(safeRedirect(undefined)).toBe('/chat')
    expect(safeRedirect('')).toBe('/chat')
  })

  it('允许自定义回退地址', () => {
    expect(safeRedirect('//evil.com', '/login')).toBe('/login')
  })
})

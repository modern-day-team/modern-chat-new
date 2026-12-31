// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'

import {
  isTopModal,
  isTopOverlay,
  registerOverlay,
  unregisterOverlay,
} from './useOverlay'

const opened: symbol[] = []

afterEach(() => {
  for (const id of opened.splice(0)) unregisterOverlay(id)
})

function open(modal: boolean) {
  const id = registerOverlay(modal)
  opened.push(id)
  return id
}

describe('useOverlay 浮层层级栈', () => {
  it('后打开的浮层在栈顶，Esc 只命中栈顶', () => {
    const drawer = open(true)
    const dialog = open(true)
    expect(isTopOverlay(drawer)).toBe(false)
    expect(isTopOverlay(dialog)).toBe(true)
    expect(isTopModal(drawer)).toBe(false)
    expect(isTopModal(dialog)).toBe(true)

    unregisterOverlay(dialog)
    expect(isTopOverlay(drawer)).toBe(true)
    expect(isTopModal(drawer)).toBe(true)
  })

  it('非模态下拉打开在模态框上时只抢 Esc，不抢 Tab 焦点环', () => {
    const dialog = open(true)
    const popup = open(false)
    expect(isTopOverlay(popup)).toBe(true)
    expect(isTopOverlay(dialog)).toBe(false)
    // 下拉是顶层，但焦点环仍由最上层模态框接管
    expect(isTopModal(dialog)).toBe(true)
    expect(isTopModal(popup)).toBe(false)

    unregisterOverlay(popup)
    expect(isTopOverlay(dialog)).toBe(true)
  })

  it('重复注销或注销空值不影响栈', () => {
    const a = open(true)
    const b = open(false)
    unregisterOverlay(a)
    unregisterOverlay(a)
    unregisterOverlay(null)
    expect(isTopOverlay(b)).toBe(true)
    expect(isTopModal(b)).toBe(false)
  })
})

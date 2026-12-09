import { describe, expect, it } from 'vitest'

import {
  MAX_SCALE,
  MIN_SCALE,
  clampPan,
  clampScale,
  oneToOneScale,
  panLimit,
  zoomTranslation,
} from './lightboxMath'

/**
 * 灯箱缩放数学的单测。
 *
 * 这里只验算数值：锚点公式、位移夹取、1:1 倍率。指针交互属于组件行为，
 * 不强求组件级测试。
 */

describe('clampScale', () => {
  it('夹在 1x–8x 之间', () => {
    expect(clampScale(0.3)).toBe(MIN_SCALE)
    expect(clampScale(3.5)).toBe(3.5)
    expect(clampScale(99)).toBe(MAX_SCALE)
  })
})

describe('zoomTranslation', () => {
  it('锚点落在视口中心时位移不产生横向分量', () => {
    const next = zoomTranslation({ tx: 0, ty: 0 }, { dx: 0, dy: 0 }, 2)
    expect(next).toEqual({ tx: 0, ty: 0 })
  })

  it('以光标为中心：放大后光标处的内容坐标保持不动', () => {
    // 视口中心为原点，光标在右侧 dx=100，当前 1x 无位移，放大到 2x
    const next = zoomTranslation({ tx: 0, ty: 0 }, { dx: 100, dy: 0 }, 2)
    // t' = d - (d - t) * k = 100 - 100*2 = -100
    expect(next.tx).toBe(-100)

    // 校验不动点：内容坐标 = (d - t) / s，缩放前后应相等
    const before = (100 - 0) / 1
    const after = (100 - next.tx) / 2
    expect(after).toBeCloseTo(before, 10)
  })

  it('缩小回 1x 时把位移带回原点附近', () => {
    const next = zoomTranslation({ tx: -100, ty: -50 }, { dx: 100, dy: 50 }, 0.5)
    expect(next.tx).toBe(0)
    expect(next.ty).toBe(0)
  })

  it('已有位移时继续放大仍保持锚点不动', () => {
    const current = { tx: -40, ty: 20 }
    const anchor = { dx: 60, dy: -30 }
    const ratio = 1.5
    const next = zoomTranslation(current, anchor, ratio)
    const before = (anchor.dx - current.tx) / 1
    const after = (anchor.dx - next.tx) / ratio
    expect(after).toBeCloseTo(before, 10)
  })
})

describe('panLimit', () => {
  it('1x 时不允许平移', () => {
    expect(panLimit({ w: 800, h: 600 }, { w: 1200, h: 800 }, 1)).toEqual({ x: 0, y: 0 })
  })

  it('放大后只放出「超出视口的那一半」', () => {
    // 图 800 宽，视口 1200：2x 后 1600 > 1200，多出 400，左右各 200
    expect(panLimit({ w: 800, h: 600 }, { w: 1200, h: 800 }, 2)).toEqual({ x: 200, y: 200 })
  })

  it('某个方向没超出时该方向为 0', () => {
    const limit = panLimit({ w: 100, h: 600 }, { w: 1200, h: 800 }, 2)
    expect(limit.x).toBe(0)
    expect(limit.y).toBe(200)
  })
})

describe('clampPan', () => {
  it('超出边界时夹回边界', () => {
    expect(clampPan({ tx: 500, ty: -500 }, { x: 200, y: 200 })).toEqual({ tx: 200, ty: -200 })
  })

  it('边界内原样返回', () => {
    expect(clampPan({ tx: 10, ty: -20 }, { x: 200, y: 200 })).toEqual({ tx: 10, ty: -20 })
  })

  it('零边界时归零', () => {
    expect(clampPan({ tx: 30, ty: 30 }, { x: 0, y: 0 })).toEqual({ tx: 0, ty: 0 })
  })
})

describe('oneToOneScale', () => {
  it('1:1 = 原图宽 / 当前显示宽', () => {
    expect(oneToOneScale(1600, 400)).toBe(4)
    expect(oneToOneScale(1200, 600)).toBe(2)
  })

  it('图片比显示区还小时不放大（返回 1x）', () => {
    expect(oneToOneScale(100, 400)).toBe(MIN_SCALE)
  })

  it('超过 8x 封顶', () => {
    expect(oneToOneScale(10000, 100)).toBe(MAX_SCALE)
  })

  it('非法尺寸返回 1x', () => {
    expect(oneToOneScale(Number.NaN, 400)).toBe(MIN_SCALE)
    expect(oneToOneScale(800, 0)).toBe(MIN_SCALE)
  })
})

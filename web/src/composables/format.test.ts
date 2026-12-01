import { describe, expect, it } from 'vitest'

import {
  dayOffset,
  formatDateLabel,
  formatDuration,
  formatFullHm,
  formatHm,
  formatLocaleDateTime,
  formatMonthDay,
  formatMonthDayHm,
  formatYmd,
} from './format'

describe('formatHm', () => {
  it('按 24 小时制补零', () => {
    expect(formatHm(new Date(2026, 0, 5, 9, 7))).toBe('09:07')
    expect(formatHm(new Date(2026, 0, 5, 23, 59))).toBe('23:59')
  })

  it('非法与空值返回空串', () => {
    expect(formatHm('')).toBe('')
    expect(formatHm(null)).toBe('')
    expect(formatHm('not-a-date')).toBe('')
  })
})

describe('日期组合', () => {
  const d = new Date(2026, 11, 1, 8, 5)

  it('M/D 与 YYYY/M/D 不补零，与既有展示一致', () => {
    expect(formatMonthDay(d)).toBe('12/1')
    expect(formatYmd(d)).toBe('2026/12/1')
  })

  it('M/D HH:mm 与 YYYY/M/D HH:mm', () => {
    expect(formatMonthDayHm(d)).toBe('12/1 08:05')
    expect(formatFullHm(d)).toBe('2026/12/1 08:05')
  })
})

describe('dayOffset', () => {
  it('今天为 0，昨天为 1，更早为 -1', () => {
    const now = new Date()
    expect(dayOffset(new Date())).toBe(0)
    const y = new Date(now)
    y.setDate(now.getDate() - 1)
    expect(dayOffset(y)).toBe(1)
    const old = new Date(now)
    old.setDate(now.getDate() - 3)
    expect(dayOffset(old)).toBe(-1)
  })
})

describe('formatDateLabel', () => {
  it('今天/昨天用调用方传入的文案，更早回退 YYYY/M/D', () => {
    const today = new Date()
    expect(formatDateLabel(today, '今天', '昨天')).toBe('今天')

    const y = new Date()
    y.setDate(today.getDate() - 1)
    expect(formatDateLabel(y, '今天', '昨天')).toBe('昨天')

    const old = new Date(2020, 4, 6, 12, 0)
    expect(formatDateLabel(old, '今天', '昨天')).toBe('2020/5/6')
  })
})

describe('formatLocaleDateTime', () => {
  it('空值给占位符，非法值原样返回', () => {
    expect(formatLocaleDateTime('')).toBe('—')
    expect(formatLocaleDateTime(null)).toBe('—')
    expect(formatLocaleDateTime('bad')).toBe('bad')
  })

  it('合法值走本地化字符串', () => {
    const d = new Date(2026, 2, 3, 10, 30)
    expect(formatLocaleDateTime(d.toISOString())).toBe(d.toLocaleString())
  })
})

describe('formatDuration', () => {
  it('mm:ss 补零，负数与小数按四舍五入归零', () => {
    expect(formatDuration(0)).toBe('00:00')
    expect(formatDuration(65)).toBe('01:05')
    expect(formatDuration(-3)).toBe('00:00')
    expect(formatDuration(59.6)).toBe('01:00')
  })

  it('超过一小时按总分钟数显示', () => {
    expect(formatDuration(3725)).toBe('62:05')
  })
})

// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'

import { formatBytes } from './localCache'

// formatBytes：把字节数格式化为人类可读字符串。
// 覆盖核心档位（B/KB/MB/GB）、档位边界（恰好进位）、异常输入（0 / NaN）。

describe('formatBytes', () => {
  it('核心档位：B / KB / MB / GB 各档正确', () => {
    expect(formatBytes(1)).toBe('1 B')
    expect(formatBytes(1024)).toBe('1.0 KB')
    expect(formatBytes(1536)).toBe('1.5 KB')
    expect(formatBytes(1024 * 1024)).toBe('1.0 MB')
    expect(formatBytes(1024 * 1024 * 1024)).toBe('1.00 GB')
  })

  it('边界：B 档最大值与 KB 档最小值', () => {
    // 1023 B 仍属 B 档
    expect(formatBytes(1023)).toBe('1023 B')
    // 1024 恰好进位到 KB
    expect(formatBytes(1024)).toBe('1.0 KB')
  })

  it('边界：KB 档最大值与 MB 档最小值', () => {
    // 1024*1024 - 1 仍属 KB 档
    expect(formatBytes(1024 * 1024 - 1)).toBe('1024.0 KB')
    // 恰好进位到 MB
    expect(formatBytes(1024 * 1024)).toBe('1.0 MB')
  })

  it('边界：MB 档最大值与 GB 档最小值', () => {
    // 1024^3 - 1 仍属 MB 档
    expect(formatBytes(1024 * 1024 * 1024 - 1)).toBe('1024.0 MB')
    // 恰好进位到 GB（GB 用两位小数）
    expect(formatBytes(1024 * 1024 * 1024)).toBe('1.00 GB')
  })

  it('大数值：超过 1GB 仍正确累加', () => {
    expect(formatBytes(2 * 1024 * 1024 * 1024)).toBe('2.00 GB')
    expect(formatBytes(10 * 1024 * 1024 * 1024)).toBe('10.00 GB')
  })

  it('异常：0 返回 0 B', () => {
    expect(formatBytes(0)).toBe('0 B')
  })

  it('异常：NaN 视为 0（!n 对 NaN 为真）', () => {
    expect(formatBytes(NaN)).toBe('0 B')
  })

  it('小数：非整数字节按浮点计算', () => {
    // 1.5 KB 档的浮点展示
    expect(formatBytes(1536.5)).toBe('1.5 KB')
  })
})

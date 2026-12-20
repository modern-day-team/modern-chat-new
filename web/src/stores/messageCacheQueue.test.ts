import { describe, expect, it, vi } from 'vitest'

import { createMessageCacheQueue } from './messageCacheQueue'

describe('消息缓存队列', () => {
  it('入队时锁定账号作用域，切号后 flush 丢弃旧条目', () => {
    vi.useFakeTimers()
    try {
      let scope = 'u:1'
      const writes: string[] = []
      const queue = createMessageCacheQueue({
        currentScope: () => scope,
        write: (s, id) => {
          writes.push(`${s}:${id}`)
        },
        delayMs: 10,
      })
      queue.schedule(5)
      scope = 'u:2'
      vi.advanceTimersByTime(20)
      expect(writes).toEqual([])
      queue.schedule(6)
      vi.advanceTimersByTime(20)
      expect(writes).toEqual(['u:2:6'])
    } finally {
      vi.useRealTimers()
    }
  })

  it('防抖合并多次调度，reset 清空待写与定时器', () => {
    vi.useFakeTimers()
    try {
      const writes: string[] = []
      const queue = createMessageCacheQueue({
        currentScope: () => 'u:1',
        write: (s, id) => {
          writes.push(`${s}:${id}`)
        },
        delayMs: 10,
      })
      queue.schedule(1)
      queue.schedule(2)
      queue.schedule(1)
      vi.advanceTimersByTime(20)
      expect(writes).toEqual(['u:1:1', 'u:1:2'])
      queue.schedule(3)
      queue.reset()
      vi.advanceTimersByTime(20)
      expect(writes).toEqual(['u:1:1', 'u:1:2'])
    } finally {
      vi.useRealTimers()
    }
  })

  it('单个条目同步写入异常不影响其它条目并记录告警', () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const writes: string[] = []
      const queue = createMessageCacheQueue({
        currentScope: () => 'u:1',
        write: (_s, id) => {
          if (id === 1) throw new Error('boom')
          writes.push(String(id))
        },
        delayMs: 10,
      })
      queue.schedule(1)
      queue.schedule(2)
      expect(() => vi.advanceTimersByTime(20)).not.toThrow()
      expect(writes).toEqual(['2'])
      expect(warn).toHaveBeenCalledTimes(1)
    } finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })

  it('异步写入拒绝不会产生未处理异常并记录告警', async () => {
    vi.useFakeTimers()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      const queue = createMessageCacheQueue({
        currentScope: () => 'u:1',
        write: () => Promise.reject(new Error('async boom')),
        delayMs: 10,
      })
      queue.schedule(1)
      vi.advanceTimersByTime(20)
      await Promise.resolve()
      await Promise.resolve()
      expect(warn).toHaveBeenCalledTimes(1)
    } finally {
      warn.mockRestore()
      vi.useRealTimers()
    }
  })
})

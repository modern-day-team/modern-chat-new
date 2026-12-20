/** 待写入本地缓存的消息队列：入队时锁定账号作用域，flush 时若已切号则丢弃旧条目。 */
export interface MessageCacheQueueOptions {
  /** 当前登录账号作用域（flush 时校验，切号后旧条目丢弃） */
  currentScope: () => string
  /** 真正写入本地缓存 */
  write: (scope: string, convId: number) => void | Promise<void>
  delayMs?: number
}

export interface MessageCacheQueue {
  schedule: (convId: number) => void
  reset: () => void
}

export function createMessageCacheQueue({ currentScope, write, delayMs = 400 }: MessageCacheQueueOptions): MessageCacheQueue {
  const pending = new Map<string, { scope: string; convId: number }>()
  let timer: ReturnType<typeof setTimeout> | undefined

  function reportWriteError(entry: { scope: string; convId: number }, error: unknown): void {
    console.warn('[cache-queue] write failed:', entry.scope, entry.convId, error)
  }

  function flush(): void {
    timer = undefined
    const scopeNow = currentScope()
    const entries = [...pending.values()]
    pending.clear()
    for (const entry of entries) {
      if (entry.scope !== scopeNow) continue
      try {
        const result = write(entry.scope, entry.convId)
        if (result && typeof result.then === 'function') {
          void result.catch((error) => reportWriteError(entry, error))
        }
      } catch (error) {
        reportWriteError(entry, error)
      }
    }
  }

  return {
    schedule(convId: number): void {
      const scope = currentScope()
      pending.set(`${scope}:${convId}`, { scope, convId })
      if (timer === undefined) timer = setTimeout(flush, delayMs)
    },
    reset(): void {
      pending.clear()
      if (timer !== undefined) {
        clearTimeout(timer)
        timer = undefined
      }
    },
  }
}

/** 待写入本地缓存的消息队列：入队时锁定账号作用域，flush 时若已切号则丢弃旧条目。 */
export interface MessageCacheQueueOptions {
  /** 当前登录账号作用域（flush 时校验，切号后旧条目丢弃） */
  currentScope: () => string
  /** 真正写入本地缓存 */
  write: (scope: string, convId: number) => void
  delayMs?: number
}

export function createMessageCacheQueue({ currentScope, write, delayMs = 400 }: MessageCacheQueueOptions) {
  const pending = new Map<string, { scope: string; convId: number }>()
  let timer: ReturnType<typeof setTimeout> | undefined

  function flush() {
    timer = undefined
    const scopeNow = currentScope()
    const entries = [...pending.values()]
    pending.clear()
    for (const entry of entries) {
      if (entry.scope !== scopeNow) continue
      try {
        write(entry.scope, entry.convId)
      } catch {
        // 单个条目写入异常不应中断其它会话的缓存写入
      }
    }
  }

  function schedule(convId: number) {
    const scope = currentScope()
    pending.set(`${scope}:${convId}`, { scope, convId })
    if (timer !== undefined) return
    timer = setTimeout(flush, delayMs)
  }

  function reset() {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
    pending.clear()
  }

  return { schedule, reset }
}

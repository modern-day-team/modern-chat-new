/**
 * 直传网络层重试：只重试 UploadNetworkError，取消与服务端 4xx/5xx 一律不重试。
 */
import { UploadNetworkError } from './xhr'

/** 可被 AbortSignal 中断的等待：取消上传时立即抛 AbortError，不必等完整个退避时间。 */
function abortableSleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('上传已取消', 'AbortError'))
      return
    }
    const onAbort = () => {
      clearTimeout(timer)
      reject(new DOMException('上传已取消', 'AbortError'))
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    signal?.addEventListener('abort', onAbort, { once: true })
    // 兜底：信号可能恰好在注册监听前就已取消，此时不会触发 abort 事件。
    if (signal?.aborted) onAbort()
  })
}

export interface UploadRetryOptions {
  attempts?: number
  signal?: AbortSignal
  backoff?: (attempt: number) => number
}

/**
 * 直传网络层失败的重试：只重试 UploadNetworkError（XHR onerror / ontimeout）；
 * AbortError 原样透传（用户主动取消），其它错误（服务端 4xx/5xx 等）不重试直接抛出。
 */
export async function withUploadRetry<T>(run: () => Promise<T>, options: UploadRetryOptions = {}): Promise<T> {
  const attempts = options.attempts ?? 3
  const backoff = options.backoff ?? ((attempt: number) => 600 * attempt)
  for (let attempt = 1; ; attempt++) {
    if (options.signal?.aborted) throw new DOMException('上传已取消', 'AbortError')
    try {
      return await run()
    } catch (error) {
      if (error instanceof DOMException && error.name === 'AbortError') throw error
      if (!(error instanceof UploadNetworkError)) throw error
      if (attempt >= attempts) throw error
      await abortableSleep(backoff(attempt), options.signal)
    }
  }
}

/** 限制同页同时探测大小的请求数，避免历史消息挂载时同时压满网络或后端限流。 */
export const VIDEO_META_CONCURRENCY = 2
let running = 0
const waiting: Array<(fromQueue: boolean) => void> = []

function abortedError(): DOMException {
  return new DOMException('Aborted', 'AbortError')
}

/**
 * ready 在拿到名额后 resolve。cancel 幂等：取消排队或撤销已领取的等待回调，
 * 或释放已拥有的名额并让出给队首。取消释放时不会重复减少正在运行的计数。
 */
export function acquireVideoMetaSlot(signal?: AbortSignal): { ready: Promise<void>; cancel: () => void } {
  let phase: 'queued' | 'granted' | 'cancelled' | 'released' = 'queued'
  let stopWaiting: () => void = () => {}
  const ready = new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      phase = 'cancelled'
      reject(abortedError())
      return
    }
    const releaseSlot = () => {
      if (phase !== 'granted') return
      phase = 'released'
      running -= 1
      const next = waiting.shift()
      if (next) {
        running += 1
        next(true)
      }
    }
    const readyToRun = (fromQueue: boolean) => {
      if (phase !== 'queued') return
      phase = 'granted'
      signal?.removeEventListener('abort', cancelSlot)
      if (!fromQueue) {
        const i = waiting.indexOf(readyToRun)
        if (i >= 0) waiting.splice(i, 1)
      }
      resolve()
    }
    const cancelSlot = () => {
      if (phase === 'queued') {
        phase = 'cancelled'
        signal?.removeEventListener('abort', cancelSlot)
        const i = waiting.indexOf(readyToRun)
        if (i >= 0) waiting.splice(i, 1)
        reject(abortedError())
      } else {
        releaseSlot()
      }
    }
    stopWaiting = () => {
      if (phase === 'queued') {
        phase = 'cancelled'
        signal?.removeEventListener('abort', cancelSlot)
        const i = waiting.indexOf(readyToRun)
        if (i >= 0) waiting.splice(i, 1)
        reject(abortedError())
      } else if (phase === 'granted') releaseSlot()
    }
    signal?.addEventListener('abort', cancelSlot, { once: true })
    if (running < VIDEO_META_CONCURRENCY && waiting.length === 0) {
      running += 1
      readyToRun(false)
    } else {
      waiting.push(readyToRun)
    }
  })
  void ready.catch(() => undefined)
  return { ready, cancel: () => stopWaiting() }
}

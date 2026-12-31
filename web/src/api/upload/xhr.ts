/**
 * 带进度的 XHR 上传（预签名 POST 直传 / 服务器 multipart 中转共用）。
 * 只有这一层碰 XMLHttpRequest；其余模块只消费 fetch 同构的 Response。
 */
import { uploadDeps } from './deps'

/**
 * 单次上传超时默认值：覆盖 30MB 视频在慢网下的传输。
 * 不设置 xhr.timeout 时 ontimeout 永远不会触发，连接半挂会让上传卡片一直停在「上传中」。
 */
export const DEFAULT_UPLOAD_TIMEOUT = 300_000

export interface XhrUploadOptions {
  method?: 'POST' | 'PUT'
  headers?: Record<string, string>
  onProgress?: (loaded: number, total: number) => void
  signal?: AbortSignal
  /** 单次尝试的超时（毫秒），默认 DEFAULT_UPLOAD_TIMEOUT */
  timeout?: number
  /** 预签名直传默认不带 Cookie：对象存储 CORS 通常不允许 credentials。 */
  withCredentials?: boolean
}

function parseResponseHeaders(raw: string): Headers {
  const headers = new Headers()
  raw
    .trim()
    .split(/[\r\n]+/)
    .forEach(line => {
      const index = line.indexOf(':')
      if (index > 0) {
        headers.append(line.slice(0, index).trim(), line.slice(index + 1).trim())
      }
    })
  return headers
}

/** 上传层的网络错误（XHR onerror / ontimeout），区别于服务端返回的 4xx/5xx。 */
export class UploadNetworkError extends Error {}

/** 用 XHR 发请求并把进度回调出来，返回与 fetch 同构的 Response。 */
export function uploadWithProgress(
  url: string,
  body: FormData | Blob,
  options: XhrUploadOptions = {},
): Promise<Response> {
  return new Promise<Response>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open(options.method ?? 'POST', url, true)
    xhr.withCredentials = options.withCredentials ?? true
    xhr.responseType = 'text'
    xhr.timeout = options.timeout ?? DEFAULT_UPLOAD_TIMEOUT

    for (const [key, value] of Object.entries(options.headers ?? {})) {
      xhr.setRequestHeader(key, value)
    }

    const signal = options.signal
    let abortHandler: (() => void) | null = null
    let settled = false
    // 结算后清理 abort 监听：否则同一 signal 上会保留指向已完成 XHR 的回调，
    // 重试/取消时还会再触发一次 abort
    const settle = (fn: () => void) => {
      if (settled) return
      settled = true
      if (abortHandler) {
        signal?.removeEventListener('abort', abortHandler)
        abortHandler = null
      }
      fn()
    }
    if (signal?.aborted) {
      reject(new DOMException('上传已取消', 'AbortError'))
      return
    }
    if (signal) {
      abortHandler = () => xhr.abort()
      signal.addEventListener('abort', abortHandler, { once: true })
    }

    xhr.upload.onprogress = event => {
      if (event.lengthComputable && options.onProgress) {
        options.onProgress(event.loaded, event.total)
      }
    }

    xhr.onload = () => {
      // 204/205/304 这类「无正文」状态不能带 body 构造 Response，
      // 否则 new Response('', { status: 204 }) 会抛 TypeError，Promise 永远不 resolve
      // （对象存储 POST 直传成功默认就是 204，上传卡片会卡在 100% 且缓存写不进去）。
      const noBody = xhr.status === 204 || xhr.status === 205 || xhr.status === 304
      try {
        const response = new Response(noBody ? null : xhr.responseText, {
          status: xhr.status,
          statusText: xhr.statusText,
          headers: parseResponseHeaders(xhr.getAllResponseHeaders()),
        })
        settle(() => resolve(response))
      } catch (error) {
        settle(() => reject(error instanceof Error ? error : new Error('上传响应解析失败')))
      }
    }
    xhr.onerror = () =>
      settle(() => reject(new UploadNetworkError(uploadDeps().translate('upload.networkFailed'))))
    xhr.onabort = () => settle(() => reject(new DOMException('上传已取消', 'AbortError')))
    xhr.ontimeout = () =>
      settle(() => reject(new UploadNetworkError(uploadDeps().translate('upload.timeout'))))

    xhr.send(body)
  })
}

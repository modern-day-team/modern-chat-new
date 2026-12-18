import { reactive } from 'vue'
import { cacheUploadedBlob } from '@/composables/uploadCache'
import { i18n } from '@/i18n'
import { useSiteStore } from '@/stores/site'

/**
 * 上传底座。
 *
 * 所有可直传类型（图片/音频/贴纸/文件/视频）优先由浏览器直传对象存储，不经过业务服务器：
 * - POST：服务端签发带 content-length-range 的表单策略，XHR 表单直传，带真实进度。
 * - PUT：服务端签发裸预签名 URL，fetch 直传（无进度，卡片直接置满），随后调 confirm 由
 *   服务端校验大小/类型并清理超限对象。
 * 直传失败时是否回退服务器 multipart 中转由站点开关 uploadRelayFallback 控制：开启才回退，
 * 关闭则抛出可读错误（绝不静默中转）。本地磁盘存储（supported=false）仍按现状走 multipart。
 */

export interface UploadTask {
  id: string
  kind: string
  name: string
  size: number
  loaded: number
  percent: number
  status: 'uploading' | 'done' | 'error' | 'cancelled'
  error: string
}

/** 上传卡片的数据源，组件直接读这个数组。 */
export const uploadTasks = reactive<UploadTask[]>([])

interface UploadRuntime {
  retry: () => void
  abort: () => void
  timer?: ReturnType<typeof setTimeout>
}

const runtimes = new Map<string, UploadRuntime>()

let authTokenProvider: () => string | null = () => null

// 全局上传并发上限：一次选多文件或快速切换上传类型时，不能让浏览器同时打开几十条 XHR。
const MAX_CONCURRENT_UPLOADS = 3
let activeUploads = 0
const uploadQueue: Array<() => void> = []
function acquireUploadSlot(): Promise<() => void> {
  const release = () => {
    activeUploads -= 1
    uploadQueue.shift()?.()
  }
  if (activeUploads < MAX_CONCURRENT_UPLOADS) {
    activeUploads += 1
    return Promise.resolve(release)
  }
  return new Promise((resolve) => {
    uploadQueue.push(() => {
      activeUploads += 1
      resolve(release)
    })
  })
}

/** 由 core/network/http.ts 注入，避免 api 层反向依赖网络层。 */
export function setAuthTokenProvider(fn: () => string | null) {
  authTokenProvider = fn
}

function nextId(): string {
  return `u${Date.now().toString(36)}${Math.random().toString(36).slice(2, 7)}`
}

function removeTask(id: string) {
  const index = uploadTasks.findIndex(t => t.id === id)
  if (index >= 0) uploadTasks.splice(index, 1)
  const runtime = runtimes.get(id)
  // 排队中或进行中的任务被移除时一并取消，避免队列回调之后再真正发起上传。
  if (runtime?.abort) runtime.abort()
  if (runtime?.timer) clearTimeout(runtime.timer)
  runtimes.delete(id)
}

export function cancelUpload(id: string) {
  const runtime = runtimes.get(id)
  const task = uploadTasks.find(t => t.id === id)
  if (!runtime || !task) return
  runtime.abort()
  task.status = 'cancelled'
  task.error = ''
  runtime.timer = setTimeout(() => removeTask(id), 3000)
}

export function retryUpload(id: string) {
  const runtime = runtimes.get(id)
  const task = uploadTasks.find(t => t.id === id)
  if (!runtime || !task) return
  if (runtime.timer) {
    clearTimeout(runtime.timer)
    runtime.timer = undefined
  }
  task.status = 'uploading'
  task.error = ''
  task.loaded = 0
  task.percent = 0
  runtime.retry()
}

export function dismissUpload(id: string) {
  removeTask(id)
}

export interface XhrUploadOptions {
  method?: 'POST' | 'PUT'
  headers?: Record<string, string>
  onProgress?: (loaded: number, total: number) => void
  signal?: AbortSignal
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

    for (const [key, value] of Object.entries(options.headers ?? {})) {
      xhr.setRequestHeader(key, value)
    }

    const signal = options.signal
    if (signal) {
      if (signal.aborted) {
        reject(new DOMException('上传已取消', 'AbortError'))
        return
      }
      signal.addEventListener('abort', () => xhr.abort(), { once: true })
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
        resolve(
          new Response(noBody ? null : xhr.responseText, {
            status: xhr.status,
            statusText: xhr.statusText,
            headers: parseResponseHeaders(xhr.getAllResponseHeaders()),
          }),
        )
      } catch (error) {
        reject(error instanceof Error ? error : new Error('上传响应解析失败'))
      }
    }
    xhr.onerror = () => reject(new UploadNetworkError('网络错误，上传失败'))
    xhr.onabort = () => reject(new DOMException('上传已取消', 'AbortError'))
    xhr.ontimeout = () => reject(new UploadNetworkError('上传超时'))

    xhr.send(body)
  })
}

export interface PresignResponse {
  supported: boolean
  kind?: string
  key?: string
  publicUrl?: string
  contentType?: string
  expiresIn?: number
  /** 新字段：带 content-length-range 的 POST policy，优于无长度约束的 PUT URL。 */
  postUrl?: string
  postFields?: Record<string, string>
  preferredMethod?: 'POST'
  /** 直传方式：POST=表单策略直传；PUT=裸预签名 URL 直传（需 confirm 校验）。 */
  method?: 'POST' | 'PUT'
  /** PUT 直传的裸上传地址（method === 'PUT' 时提供）。 */
  uploadUrl?: string
  /**
   * supported === false 的原因（后端只在失败时下发）：
   * local_storage = 本地磁盘存储，本来就没有直传能力，继续走中转；
   * presign_failed = 已配置对象存储但签名失败，必须按直传失败暴露原因。
   */
  reason?: 'local_storage' | 'presign_failed'
}

/** 与后端 presignKindMax 对齐：所有上传类型都应优先直传对象存储。 */
const PRESIGNABLE_KINDS = new Set(['image', 'audio', 'sticker', 'file', 'video'])

/** 服务端不支持的 kd 返回 null，调用方回退 multipart。 */
export async function requestPresign(
  kind: string,
  name: string,
  size: number,
  contentType: string,
): Promise<PresignResponse | null> {
  const token = authTokenProvider()
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`

  const response = await fetch('/api/upload/presign', {
    method: 'POST',
    headers,
    body: JSON.stringify({ kind, name, size, contentType }),
    // 不能绕过 http.ts 的 15s 超时：代理挂起时上传卡片会永远停在“上传中”。
    signal: AbortSignal.timeout(15000),
  })
  if (!response.ok) return null

  const payload = await response.json().catch(() => null)
  if (!payload) return null
  const data = (payload as { data?: unknown }).data ?? payload
  return data as PresignResponse
}

/** 把文件通过带长度约束的 POST policy 直传对象存储，返回是否成功。 */
export async function postToPresigned(
  postUrl: string,
  fields: Record<string, string>,
  blob: Blob,
  name: string,
  options: { onProgress?: (loaded: number, total: number) => void; signal?: AbortSignal } = {},
): Promise<boolean> {
  const body = new FormData()
  // 策略字段必须全部出现在 file 之前；服务端签发的字段已含 Content-Type。
  for (const [key, value] of Object.entries(fields)) body.append(key, value)
  body.append('file', blob, name)

  // 直传走 CDN 加速域名时偶发 522（EdgeOne 回源超时），网络层失败自动重试；
  // policy 15 分钟内可重复使用且同 key 覆盖写，重试安全。
  try {
    return await withUploadRetry(
      async () => {
        const response = await uploadWithProgress(postUrl, body, {
          method: 'POST',
          onProgress: options.onProgress,
          signal: options.signal,
          withCredentials: false,
        })
        return response.ok
      },
      { signal: options.signal },
    )
  } catch (error) {
    // 重试耗尽后把网络层失败翻译成可操作提示：加速域名不可达 / DNS 或 TLS 出错 / 被 CORS 拦截 / CDN 522
    // 与服务端返回 4xx/5xx 是两类根因，前者翻 CDN 与桶的 CORS、回源配置，后者看 policy 与签名。
    if (error instanceof UploadNetworkError) throw new Error(i18n.global.t('upload.directNetworkFailed'))
    throw error
  }
}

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

/**
 * 裸 PUT 直传对象存储：必须带 Content-Type，2xx 即成功。
 * 走 fetch 而非 XHR，所以没有上传进度；调用方应在调用前把进度置满。
 */
export async function putToPresigned(
  uploadUrl: string,
  contentType: string,
  blob: Blob,
  options: { signal?: AbortSignal } = {},
): Promise<boolean> {
  const response = await fetch(uploadUrl, {
    method: 'PUT',
    headers: { 'Content-Type': contentType },
    body: blob,
    signal: options.signal,
  })
  return response.ok
}

/**
 * 直传确认：PUT 预签名不绑定文件大小，必须由服务端在 confirm 阶段 HEAD 校验大小/类型，
 * 并清理超限对象；返回最终可访问的 url。仅 method === 'PUT' 时调用。
 */
export async function confirmUpload(
  kind: string,
  key: string,
  size: number,
): Promise<{ url: string; size: number; contentType: string }> {
  const token = authTokenProvider()
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`

  const response = await fetch('/api/upload/confirm', {
    method: 'POST',
    headers,
    body: JSON.stringify({ kind, key, size }),
    signal: AbortSignal.timeout(15000),
  })
  const text = await response.text().catch(() => '')
  let payload: unknown = null
  try {
    payload = text ? JSON.parse(text) : null
  } catch {
    payload = null
  }
  if (!response.ok) {
    const data = payload as { error?: string; message?: string } | null
    throw new Error(data?.error || data?.message || errorMessageOf(text, response.status))
  }
  const data = ((payload as { data?: unknown } | null)?.data ?? payload) as
    | { url?: string; size?: number; contentType?: string }
    | null
  if (!data || typeof data.url !== 'string' || !data.url) {
    throw new Error(i18n.global.t('upload.confirmFailed'))
  }
  return {
    url: data.url,
    size: typeof data.size === 'number' ? data.size : size,
    contentType: data.contentType ?? '',
  }
}

/** 读取站点「直传失败是否允许服务器中转」开关；读不到时按保守默认 false（不回退）。 */
function relayFallbackEnabled(): boolean {
  try {
    return useSiteStore().config.uploadRelayFallback === true
  } catch {
    // 无激活 pinia（如个别独立调用方）时保守回退为 false。
    return false
  }
}

interface Envelope<T> {
  data?: T
  message?: string
  msg?: string
  code?: number | string
}

/** 上传接口返回里的字段子集：只关心本地缓存要用的 url。 */
interface UploadResultLike {
  url?: string
}

/**
 * 把 unwrapEnvelope 的结果收窄成 UploadResultLike。
 * 响应体可能不是对象（纯文本、null），这里统一给出一个可安全取字段的视图。
 */
function asUploadResult<T>(body: T): UploadResultLike {
  if (body && typeof body === 'object') return body as UploadResultLike
  return {}
}

function unwrapEnvelope<T>(text: string): T {
  if (!text) return undefined as unknown as T
  let payload: unknown
  try {
    payload = JSON.parse(text)
  } catch {
    return text as unknown as T
  }
  if (payload && typeof payload === 'object') {
    const envelope = payload as Envelope<T>
    const looksWrapped = 'data' in envelope && ('code' in envelope || 'message' in envelope || 'msg' in envelope)
    if (looksWrapped) return envelope.data as T
  }
  return payload as T
}

function errorMessageOf(text: string, status: number): string {
  if (text) {
    try {
      const payload = JSON.parse(text) as Envelope<unknown>
      const message = payload?.message || payload?.msg
      if (message) return String(message)
    } catch {
      // 非 JSON 错误体，退回状态码文案
    }
  }
  return `上传失败 (${status})`
}

export interface TrackedUploadInput {
  /** 后端 multipart 路径，例如 /upload?kind=image（不含 /api 前缀）。 */
  path: string
  /** 接口前缀，例如 /api。 */
  base: string
  blob: Blob
  name: string
  kind: string
  /** 原 FormData 里除 file 以外的字段，回退 multipart 时要一并带上。 */
  extra?: Array<[string, string]>
  contentType?: string
}

/** 上传主流程：建卡片 → 直传或 multipart → 更新进度 → 返回接口体。 */
export function runTrackedUpload<T>(input: TrackedUploadInput): Promise<T> {
  const id = nextId()
  // 注意：必须用 reactive 包一层再 push。直接 push 裸对象时，组件读到的是
  // 数组代理里惰性包装出的 reactive 代理，而 upload 主流程持有的是裸对象，
  // 对裸对象的赋值不会触发依赖，进度卡片会永远停在 0%。
  const task = reactive<UploadTask>({
    id,
    kind: input.kind,
    name: input.name,
    size: input.blob.size,
    loaded: 0,
    percent: 0,
    status: 'uploading',
    error: '',
  })
  uploadTasks.push(task)

  const applyProgress = (loaded: number, total: number) => {
    task.loaded = loaded
    task.percent = total > 0 ? Math.min(100, Math.round((loaded / total) * 100)) : 100
  }

  let cancelRequested = false
  let abortActive: (() => void) | null = null
  const abortError = () => new DOMException('The operation was aborted.', 'AbortError')

  const attempt = async (): Promise<T> => {
    const controller = new AbortController()
    abortActive = () => controller.abort()
    if (cancelRequested) controller.abort()

    if (PRESIGNABLE_KINDS.has(input.kind)) {
      let presign: PresignResponse | null = null
      try {
        presign = await requestPresign(input.kind, input.name, input.blob.size, input.contentType ?? input.blob.type)
      } catch {
        presign = null
      }

      // 直传失败原因；非空表示本次直传失败，是否回退由站点开关决定。
      let directError: unknown = null

      if (presign?.supported) {
        const method = presign.method ?? (presign.postUrl && presign.postFields ? 'POST' : undefined)
        try {
          if (method === 'POST' && presign.postUrl && presign.postFields && presign.publicUrl) {
            // 表单直传：策略已签入 content-length-range，长度已受约束，无需再 confirm。
            const ok = await postToPresigned(presign.postUrl, presign.postFields, input.blob, input.name, {
              onProgress: applyProgress,
              signal: controller.signal,
            })
            if (ok) {
              applyProgress(input.blob.size, input.blob.size)
              // 发送端本地缓存：记住"这份 Blob 对应这个 URL"，之后再渲染就不用回源。
              void cacheUploadedBlob(presign.publicUrl, input.blob)
              return { url: presign.publicUrl, size: input.blob.size, kind: input.kind } as unknown as T
            }
            directError = new Error(i18n.global.t('upload.directFailed'))
          } else if (method === 'PUT' && presign.uploadUrl && presign.key) {
            // fetch 直传没有上传进度回调：调用前置满，避免进度卡片停在 0%。
            applyProgress(input.blob.size, input.blob.size)
            const ok = await putToPresigned(
              presign.uploadUrl,
              presign.contentType ?? input.blob.type,
              input.blob,
              { signal: controller.signal },
            )
            if (ok) {
              // PUT 预签名不绑定长度：必须由服务端 confirm 校验大小/类型并清理超限对象。
              const confirmed = await confirmUpload(input.kind, presign.key, input.blob.size)
              void cacheUploadedBlob(confirmed.url, input.blob)
              return { url: confirmed.url, size: confirmed.size, kind: input.kind } as unknown as T
            }
            directError = new Error(i18n.global.t('upload.directFailed'))
          } else {
            // supported=true 但缺少必要字段（旧服务端/签名异常）：视为一次直传失败。
            directError = new Error(i18n.global.t('upload.directFailed'))
          }
        } catch (error) {
          // 取消上传不算失败，直接冒泡，避免被当成直传错误再走中转或弹提示。
          if (error instanceof DOMException && error.name === 'AbortError') throw error
          // 网络错误、签名错误、confirm 校验失败等都记录原因，交给下面按开关处理；
          // 保留原始 message（如直传网络失败的专用提示），不再统一覆盖成一句泛化文案。
          directError =
            error instanceof Error && error.message
              ? error
              : new Error(i18n.global.t('upload.directFailed'))
        }
      } else if (!presign) {
        // presign 请求本身失败（网络/500 等）：按直传失败处理，是否回退由开关决定。
        directError = new Error(i18n.global.t('upload.directFailed'))
      } else if (presign.supported === false && presign.reason === 'presign_failed') {
        // 已配置对象存储但签名失败：不能当成「本地存储不支持直传」静默走 multipart，
        // 否则真实原因会被中转路径的 403 文案盖住。
        directError = new Error(i18n.global.t('upload.directFailed'))
      }
      // presign.supported === false 且本地磁盘存储：继续走 multipart 中转，不算失败。

      if (directError && !relayFallbackEnabled()) {
        // 契约要求：直传失败且未开启中转时不得静默中转，必须抛出可读错误。
        const message =
          directError instanceof Error && directError.message
            ? directError.message
            : i18n.global.t('upload.directFailed')
        throw new Error(message)
      }
    }

    const form = new FormData()
    for (const [key, value] of input.extra ?? []) form.append(key, value)
    form.append('file', input.blob, input.name)

    // multipart 走业务服务器的 Auth 中间件，只认 Authorization 头；
    // 不能只依赖登录 cookie，否则本地存储（无对象存储）上传会 401。
    const token = authTokenProvider()
    const headers: Record<string, string> = {}
    if (token) headers.Authorization = `Bearer ${token}`

    const response = await uploadWithProgress(input.base + input.path, form, {
      headers,
      onProgress: applyProgress,
      signal: controller.signal,
    })
    const text = await response.text()
    if (!response.ok) throw new Error(errorMessageOf(text, response.status))
    const body = unwrapEnvelope<T>(text)
    // 中转路径同样记录本地缓存：服务端已把文件落库/落桶，URL 与 Blob 一一对应。
    const uploadedUrl = asUploadResult(body).url
    if (typeof uploadedUrl === 'string' && uploadedUrl) void cacheUploadedBlob(uploadedUrl, input.blob)
    return body
  }

  return new Promise<T>((resolve, reject) => {
    const start = () => {
      void acquireUploadSlot().then((release) => {
        // 排队期间被取消：拿到槽位后直接作废并释放，不能继续真正上传。
        if (cancelRequested) {
          release()
          task.status = 'cancelled'
          reject(abortError())
          return
        }
        task.status = 'uploading'
        attempt()
          .then(result => {
            task.status = 'done'
            task.percent = 100
            resolve(result)
            const timer = setTimeout(() => removeTask(id), 2500)
            const runtime = runtimes.get(id)
            if (runtime) runtime.timer = timer
          })
          .catch((error: unknown) => {
            if (error instanceof DOMException && error.name === 'AbortError') {
              task.status = 'cancelled'
              reject(error)
              return
            }
            task.status = 'error'
            task.error = error instanceof Error ? error.message : String(error)
            reject(error)
          })
          .finally(() => {
            abortActive = null
            release()
          })
      })
    }

    runtimes.set(id, {
      retry: () => {
        cancelRequested = false
        abortActive = null
        start()
      },
      // 不能在这里递归调用 runtime.abort()（它指向自己）；只标记取消并中止当前请求。
      abort: () => {
        if (cancelRequested) return
        cancelRequested = true
        abortActive?.()
      },
    })
    start()
  })
}
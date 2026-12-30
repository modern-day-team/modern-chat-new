import { runTrackedUpload, setAuthTokenProvider } from './upload'
/** REST 客户端：统一前缀 /api、Bearer 鉴权、错误归一。 */

const BASE = '/api'
const TOKEN_KEY = 'mc_token'
const DEVICE_ID_KEY = 'mc_device_id'

/** 浏览器profile 内持久设备 ID：让「Chrome · Windows」相同的两台设备不再合并成一个会话。 */
function getDeviceId(): string {
  try {
    let id = localStorage.getItem(DEVICE_ID_KEY) ?? ''
    if (!id) {
      id =
        typeof crypto.randomUUID === 'function'
          ? crypto.randomUUID()
          : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
      localStorage.setItem(DEVICE_ID_KEY, id)
    }
    return id
  } catch {
    // 隐私模式禁用 localStorage 时退回空串，后端按平台 + UA 生成稳定指纹
    return ''
  }
}

import { version as appVersion } from '../../../package.json'

/** 从 UA 解析简洁客户端标签，供设置页「登录设备」直接展示。 */
function detectClientType(): string {
  if (typeof navigator === 'undefined' || !navigator.userAgent) return 'browser'
  const ua = navigator.userAgent
  const browser = /Edg\//.test(ua)
    ? 'Edge'
    : /OPR\//.test(ua)
      ? 'Opera'
      : /Firefox\//.test(ua)
        ? 'Firefox'
        : /Chrome\//.test(ua)
          ? 'Chrome'
          : /Version\/.*Safari\//.test(ua)
            ? 'Safari'
            : 'Browser'
  const os = /Windows NT/.test(ua)
    ? 'Windows'
    : /Android/.test(ua)
      ? 'Android'
      : /iPhone|iPad|iPod/.test(ua)
        ? 'iOS'
        : /Mac OS X/.test(ua)
          ? 'macOS'
          : /Linux/.test(ua)
            ? 'Linux'
            : ''
  // 界面/设备名分隔用「 | 」：项目红线禁用中点「·」
  return [browser, os].filter(Boolean).join(' | ')
}

/**
 * 客户端标识：服务端据此在会话列表里区分 Web / 桌面 / 移动端。
 * Web 端上报解析后的浏览器 + 系统，旧会话中的 browser 仍按「网页」展示。
 */
export const CLIENT_IDENTITY = {
  platform: 'web',
  clientType: detectClientType(),
  appVersion,
} as const

const CLIENT_HEADERS: Record<string, string> = {
  'X-Client-Platform': CLIENT_IDENTITY.platform,
  'X-Client-Type': CLIENT_IDENTITY.clientType,
  'X-Client-Version': CLIENT_IDENTITY.appVersion,
  'X-Client-Device-ID': getDeviceId(),
}

/**
 * 请求超时。
 * 没有超时的话，代理/扩展/后端任一环节挂住时 fetch 会永久 pending，
 * 页面上的 loading 转圈也就永远不会停。超时后统一抛出可读错误，让调用方的
 * finally 能正常收尾。
 */
const REQUEST_TIMEOUT = 15_000

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export function getToken(): string {
  return localStorage.getItem(TOKEN_KEY) ?? ''
}

export function setToken(token: string) {
  if (token) localStorage.setItem(TOKEN_KEY, token)
  else localStorage.removeItem(TOKEN_KEY)
}

/**
 * 401 处理钩子：由 auth store 注册，用来同步清掉 Pinia 里的 token/user。
 * 只清 localStorage 会让内存中的 store 仍是「已登录」，路由守卫与页面状态会失真。
 */
let unauthorizedHandler: (() => void) | null = null

export function onUnauthorized(fn: () => void) {
  unauthorizedHandler = fn
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'
  body?: unknown
  query?: Record<string, string | number | boolean | undefined>
  /**
   * 公开接口（如旧站迁移自动登录）：不携带 Authorization 头，401 也不清理登录态、
   * 不跳登录页——失败由调用方就地展示错误（票据失效 ≠ 会话失效）。
   */
  skipAuth?: boolean
  /** 可取消的请求：仅取消本次调用，不伪造登录失效；调用方按 abort 区分放弃与网络错误。 */
  signal?: AbortSignal
}

/**
 * 401 统一回登录页，并带上来源：
 * 不带 redirect 的话，会话中途过期后用户只能落到 /chat，
 * 正在看的 /join/:token、/settings 就回不去了。
 *
 * 部署在 /app/ 下：location 里的路径带 base，而 router.push 用的是不含 base 的
 * 站内路径，所以这里先剥掉 base 再拼 redirect；跳转 URL 本身要带 base。
 */
function redirectToLogin() {
  // BASE_URL 一定以 / 结尾（'/app/'）；root 是不带尾斜杠的 '/app'
  const root = import.meta.env.BASE_URL.replace(/\/$/, '')
  const loginPath = `${root}/login`
  const p = location.pathname
  if (p === loginPath || p.startsWith(`${loginPath}/`)) return
  // 只有真正带 base 前缀时才剥；否则（'/'、'/app' 等）一律当成根路径，
  // 避免盲切 root.length 个字符把 /chatx 切成 htx 这类错路径
  const relative = p.startsWith(`${root}/`) ? p.slice(root.length) : '/'
  const from = relative + location.search
  location.href = from === '/chat' ? loginPath : `${loginPath}?redirect=${encodeURIComponent(from)}`
}

function buildUrl(path: string, query?: RequestOptions['query']): string {
  if (!query) return BASE + path
  const params = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v !== undefined && v !== '') params.set(k, String(v))
  }
  const qs = params.toString()
  return BASE + path + (qs ? `?${qs}` : '')
}

/**
 * 强制超时包装。
 * 只用 AbortController 不够：第三方扩展若包装了 window.fetch 却没有把 signal
 * 透传下去，abort 不会让它的 Promise 结算，页面 loading 就会永久转圈。
 * 这里用 Promise.race 保证调用方一定在超时时间内拿到结果，并顺手 abort 清理底层请求。
 */
function withTimeout<T>(
  task: Promise<T>,
  ms: number,
  message: string,
  ctrl: AbortController,
): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      ctrl.abort()
      reject(new ApiError(0, message))
    }, ms)
  })
  return Promise.race([task, timeout]).finally(() => {
    if (timer) clearTimeout(timer)
  })
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  if (opts.signal?.aborted) throw new DOMException('Aborted', 'AbortError')
  const token = opts.skipAuth ? '' : getToken()
  const ctrl = new AbortController()
  const abortFromCaller = () => ctrl.abort()
  opts.signal?.addEventListener('abort', abortFromCaller, { once: true })
  const run = async (): Promise<T> => {
    let res: Response
    try {
      res = await fetch(buildUrl(path, opts.query), {
        method: opts.method ?? 'GET',
        headers: {
          'Content-Type': 'application/json',
          ...CLIENT_HEADERS,
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
        },
        body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
        signal: ctrl.signal,
      })
    } catch (e) {
      // 调用方主动取消（AbortSignal）：原样抛 AbortError，不能误报成超时/网络错误，
      // 否则调用方按 abort 区分「放弃请求」与「失败重试」的判断会失效
      if (opts.signal?.aborted) throw new DOMException('Aborted', 'AbortError')
      // fetch 只在网络层失败时抛 TypeError("Failed to fetch")：包装成可读中文，
      // 否则 te() 会把英文原文直接弹给中文用户
      const aborted = (e as Error)?.name === 'AbortError'
      throw new ApiError(0, aborted ? '请求超时，请稍后重试' : '网络连接失败，请检查网络后重试')
    }

    // token 失效/被封禁：清登录态回登录页（skipAuth 的公开接口除外）
    if (res.status === 401 && !opts.skipAuth) {
      if (opts.signal?.aborted) throw new DOMException('Aborted', 'AbortError')
      setToken('')
      unauthorizedHandler?.()
      redirectToLogin()
      throw new ApiError(401, '登录已失效，请重新登录')
    }

    // 2xx 也要校验响应体：代理错误页/截断响应会返回 HTML 或空体，
    // 直接 `as T` 会把 `{}` 当数组/对象下发，调用方再 .map/.filter 就整块白屏。
    const raw = await res.text()
    let data: Record<string, unknown> = {}
    if (raw) {
      try {
        const parsed: unknown = JSON.parse(raw)
        if (parsed !== null && typeof parsed === 'object') {
          data = parsed as Record<string, unknown>
        } else if (res.ok) {
          throw new ApiError(502, '服务返回了非对象响应')
        }
      } catch (e) {
        if (e instanceof ApiError) throw e
        if (res.ok) throw new ApiError(502, '服务返回了无法解析的响应')
      }
    }
    if (!res.ok) {
      throw new ApiError(
        res.status,
        typeof data.error === 'string' ? data.error : `请求失败（${res.status}）`,
      )
    }
    return data as T
  }
  return withTimeout(run(), REQUEST_TIMEOUT, '请求超时，请稍后重试', ctrl).finally(() =>
    opts.signal?.removeEventListener('abort', abortFromCaller),
  )
}

/**
 * multipart 上传。不能复用 request()：那里固定写死 Content-Type: application/json，
 * 而 FormData 必须让浏览器自己补 boundary（手工设会导致后端解析失败）。
 */
async function upload<T>(path: string, form: FormData): Promise<T> {
  const raw = form.get('file')
  if (!(raw instanceof Blob)) throw new Error('缺少上传文件')
  const fileName = raw instanceof File && raw.name ? raw.name : 'upload'
  const kindMatch = /[?&]kind=([a-z]+)/.exec(path)
  const extra: Array<[string, string]> = []
  form.forEach((value, key) => {
    if (key !== 'file' && typeof value === 'string') extra.push([key, value])
  })
  return runTrackedUpload<T>({
    path,
    base: BASE,
    blob: raw,
    name: fileName,
    kind: kindMatch?.[1] ?? 'file',
    extra,
    contentType: raw.type,
  })
}

/**
 * 非 JSON 封装的请求（插件代码下载、octet-stream 上传、按 URL 安装）。
 * 这些路径原先直接裸调 fetch：没有超时（代理挂住时永久 pending），
 * 也没有 401 处理。这里与 request() 共用超时/鉴权/401 逻辑。
 */
export async function rawFetch(
  path: string,
  init: RequestInit = {},
  timeoutMs = REQUEST_TIMEOUT,
): Promise<Response> {
  const callerSignal = init.signal ?? undefined
  if (callerSignal?.aborted) throw new DOMException('Aborted', 'AbortError')
  const token = getToken()
  const ctrl = new AbortController()
  const abortFromCaller = () => ctrl.abort()
  callerSignal?.addEventListener('abort', abortFromCaller, { once: true })
  const run = async (): Promise<Response> => {
    let res: Response
    try {
      const headers: Record<string, string> = {
        ...CLIENT_HEADERS,
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      }
      const extra = init.headers as Record<string, string> | undefined
      if (extra) Object.assign(headers, extra)
      res = await fetch(path, {
        ...init,
        headers,
        signal: ctrl.signal,
      })
    } catch (e) {
      // 调用方取消优先按 AbortError 透传，其余才归一为超时 / 网络失败
      if (callerSignal?.aborted) throw new DOMException('Aborted', 'AbortError')
      const aborted = (e as Error)?.name === 'AbortError'
      throw new ApiError(0, aborted ? '请求超时，请稍后重试' : '网络连接失败，请检查网络后重试')
    }
    if (res.status === 401) {
      if (callerSignal?.aborted) throw new DOMException('Aborted', 'AbortError')
      setToken('')
      unauthorizedHandler?.()
      redirectToLogin()
      throw new ApiError(401, '登录已失效，请重新登录')
    }
    return res
  }
  try {
    return await withTimeout(run(), timeoutMs, '请求超时，请稍后重试', ctrl)
  } finally {
    callerSignal?.removeEventListener('abort', abortFromCaller)
  }
}

/**
 * 页面卸载 / 刷新时仍需发出的 POST（退出登录下发过期 cookie）。
 * keepalive 请求不能走 request() 的 AbortController 超时，单独封装为统一出口，
 * 避免各 store 裸调 fetch 绕过鉴权头与错误归一。失败静默（本地登出照常完成）。
 */
export function keepalivePost(path: string): void {
  const token = getToken()
  void fetch(`/api${path}`, {
    method: 'POST',
    keepalive: true,
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  }).catch(() => undefined)
}

export const http = {
  getAbortable: <T>(path: string, query?: RequestOptions['query'], signal?: AbortSignal) =>
    request<T>(path, { query, signal }),
  get: <T>(path: string, query?: RequestOptions['query']) => request<T>(path, { query }),
  upload,
  post: <T>(path: string, body?: unknown, opts?: { skipAuth?: boolean }) =>
    request<T>(path, { method: 'POST', body, skipAuth: opts?.skipAuth }),
  put: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PUT', body }),
  patch: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PATCH', body }),
  delete: <T>(path: string) => request<T>(path, { method: 'DELETE' }),
}

// 让 XHR 上传复用同一套鉴权 token。
setAuthTokenProvider(getToken)

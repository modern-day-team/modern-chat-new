/**
 * 文件下载统一入口（文件消息 / 群文件 / 图片另存共用）。
 *
 * 为什么不能只写 `<a href download>`：
 *   - `download` 属性只对**同源**地址生效。文件本体多在对象存储/CDN 直链上，
 *     跨域时浏览器直接忽略该属性，变成「新标签打开」——txt / 图片被当网页
 *     预览，用户根本拿不到文件（线上就是这样坏的）；
 *   - 本站 `/uploads` 的响应也没带 `Content-Disposition: attachment`。
 * 所以统一 fetch → blob → objectURL → `<a download="原始文件名">`：
 * 既绕开跨域限制，也不依赖服务端响应头。只有 fetch 本身失败（CORS / 401 /
 * 网络断 / 超时）时才回退新窗口打开，并让调用方提示用户手动保存。
 */

export interface DownloadOptions {
  /** 建议文件名（含扩展名）。缺省时从 URL 的 name 查询参数反解，再退到路径末段。 */
  fileName?: string
  /** fetch 失败时是否回退 window.open，默认 true（至少让用户拿到文件） */
  fallbackOpen?: boolean
  /** 单次下载的超时毫秒数，默认 30 秒；只有单测需要调小 */
  timeoutMs?: number
}

/**
 * - `ok`：已交给浏览器下载
 * - `fallback`：未能取到 blob，已在新窗口打开（需提示用户手动保存）
 * - `busy`：同一地址正在下载中，本次点击被忽略（防抖）
 * - `failed`：取不到 blob 且新窗口也被拦截
 */
export type DownloadOutcome = 'ok' | 'fallback' | 'busy' | 'failed'

/** 正在下载的地址：重复点击直接忽略，避免连点下载出多份 */
const inFlight = new Set<string>()

const DEFAULT_NAME = 'file'

/** 单次下载的总超时：网络半死时不能让 inFlight 永久占着这个地址 */
const DOWNLOAD_TIMEOUT_MS = 30_000

/** 文件名长度上限（按码点计，不按 UTF-16 单元） */
const MAX_NAME_LEN = 120

/** 相对地址解析基准：测试与 SSR 环境没有 location 时给一个占位 origin */
function baseOrigin(): string {
  if (typeof location !== 'undefined' && location.origin) return location.origin
  return 'http://localhost'
}

/**
 * 文件名清洗：去掉路径分隔符与各平台非法字符（下载名会进内核的文件名参数，
 * 带分隔符会被截断成奇怪的名字），并限制长度避免超长文件名失败。
 *
 * 长度按**码点**截断：`slice` 数的是 UTF-16 单元，emoji 这类代理对会被切成
 * 半个字符，落盘时变成乱码替换符。
 */
export function sanitizeFileName(name: string): string {
  const kept: string[] = []
  for (const ch of name) {
    const code = ch.codePointAt(0) ?? 0
    // 控制字符（换行、制表符等）会让文件名落盘失败，直接丢弃
    if (code < 32 || code === 127) continue
    kept.push(/[\\/:*?"<>|]/.test(ch) ? '_' : ch)
  }
  const cleaned = kept.join('').trim().replace(/^\.+/, '')
  return Array.from(cleaned).slice(0, MAX_NAME_LEN).join('') || DEFAULT_NAME
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}

/**
 * 从下载地址里取回原始文件名。
 *
 * 本站上传的文件消息把原始文件名放在 `name` 查询参数（URL 编码），它比路径末段
 * （服务端生成的无意义键名）更可信，所以优先用它。注意上传拿到的是预签名地址，
 * 本身就可能带 `?X-Signature=...`，因此参数既可能是 `?name=` 也可能是 `&name=`，
 * 不能用字符串 indexOf('?name=') 判——这里统一交给 URLSearchParams 解析。
 */
export function fileNameFromUrl(url: string, fallback = DEFAULT_NAME): string {
  const raw = (url ?? '').trim()
  if (!raw) return sanitizeFileName(fallback)

  let parsed: URL | null = null
  try {
    // 相对地址（本站 /uploads/...）用当前 origin 补全；绝对地址原样解析
    parsed = new URL(raw, baseOrigin())
  } catch {
    parsed = null
  }

  if (parsed) {
    const fromQuery = parsed.searchParams.get('name')
    if (fromQuery && fromQuery.trim()) return sanitizeFileName(fromQuery.trim())
    // hash 已由 URL 解析分离，pathname 里不会混进 `#...`
    const base = parsed.pathname.split('/').pop() ?? ''
    const name = safeDecode(base).trim()
    return sanitizeFileName(name || fallback)
  }

  // URL 构造失败（畸形地址）时退回手工拆分：先切 hash，再切查询串
  const withoutHash = raw.split('#')[0] ?? ''
  const path = withoutHash.split('?')[0] ?? ''
  const base = path.split('/').pop() ?? ''
  const name = safeDecode(base).trim()
  return sanitizeFileName(name || fallback)
}

/** 用 blob 触发一次浏览器下载；对象 URL 延迟回收（立刻 revoke 会让部分浏览器下载中断） */
function saveBlob(blob: Blob, name: string) {
  const objectUrl = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = objectUrl
  a.download = name
  a.rel = 'noopener'
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
  window.setTimeout(() => URL.revokeObjectURL(objectUrl), 60_000)
}

/**
 * 回退：把地址交给浏览器自己打开。
 *
 * 不能用 `window.open(url, '_blank', 'noopener,noreferrer')`：规范要求带
 * noopener 时返回 null，于是「新窗口明明开了」却被判成失败。这里两参数打开、
 * 再把 opener 置空，语义等价且能拿到窗口引用。
 */
function openInNewWindow(url: string): boolean {
  if (typeof window === 'undefined') return false
  const w = window.open(url, '_blank')
  if (!w) return false
  try {
    w.opener = null
  } catch {
    /* 跨域窗口读不到 opener 时忽略 */
  }
  return true
}

/**
 * 下载一个文件。
 *
 * 不做 `credentials: 'include'`：默认的 `same-origin` 已经给本站 `/uploads`
 * 带上登录 cookie，跨域直链则保持不带凭据——否则会要求 CDN 的 CORS 允许
 * 凭据，反而把本来能直连的公开文件挡掉。
 */
export async function downloadFile(rawUrl: string, options: DownloadOptions = {}): Promise<DownloadOutcome> {
  const url = (rawUrl ?? '').trim()
  if (!url) return 'failed'
  if (inFlight.has(url)) return 'busy'
  inFlight.add(url)

  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  let timer: ReturnType<typeof setTimeout> | undefined
  if (controller) {
    timer = setTimeout(() => controller.abort(), options.timeoutMs ?? DOWNLOAD_TIMEOUT_MS)
  }

  try {
    const res = await fetch(url, controller ? { signal: controller.signal } : undefined)
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const blob = await res.blob()
    // 少数 CDN 用 200 返回空体 / 错误页，空 blob 下载下来是坏文件
    if (!blob.size) throw new Error('empty body')
    const name = options.fileName ? sanitizeFileName(options.fileName) : fileNameFromUrl(url)
    saveBlob(blob, name)
    return 'ok'
  } catch {
    // 回退：直接把地址交给浏览器（服务端若配了 Content-Disposition 仍能下载）
    if (options.fallbackOpen !== false && openInNewWindow(url)) return 'fallback'
    return 'failed'
  } finally {
    clearTimeout(timer)
    inFlight.delete(url)
  }
}
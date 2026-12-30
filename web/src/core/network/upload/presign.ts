/**
 * 对象存储直传：签发 → 直传 → 确认。
 *
 * - POST：服务端签发带 content-length-range 的表单策略，XHR 表单直传，带真实进度。
 * - PUT：服务端签发裸预签名 URL，fetch 直传（无进度），随后 confirm 由服务端校验
 *   大小/类型并清理超限对象。
 *
 * 本地磁盘存储（supported=false）在这里返回 null / supported=false，由 tracked.ts
 * 决定是否回退 multipart 中转。
 */
import { i18n } from '@/i18n'

import { errorMessageOf } from './env'
import { withUploadRetry } from './retry'
import { currentAuthToken } from './task'
import { uploadWithProgress, UploadNetworkError } from './xhr'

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
export const PRESIGNABLE_KINDS = new Set(['image', 'audio', 'sticker', 'file', 'video'])

/** 服务端不支持的 kd 返回 null，调用方回退 multipart。 */
export async function requestPresign(
  kind: string,
  name: string,
  size: number,
  contentType: string,
): Promise<PresignResponse | null> {
  const token = currentAuthToken()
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
  try {
    return await withUploadRetry(
      async () => {
        const response = await fetch(uploadUrl, {
          method: 'PUT',
          headers: { 'Content-Type': contentType },
          body: blob,
          signal: options.signal,
        }).catch((error: unknown) => {
          if (error instanceof DOMException && error.name === 'AbortError') throw error
          // fetch 网络层失败（DNS/TLS/CORS/超时）与 POST 直传走同一重试与提示
          throw new UploadNetworkError('网络错误，直传失败')
        })
        return response.ok
      },
      { signal: options.signal },
    )
  } catch (error) {
    if (error instanceof DOMException && error.name === 'AbortError') throw error
    if (error instanceof UploadNetworkError) throw new Error(i18n.global.t('upload.directNetworkFailed'))
    throw error
  }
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
  const token = currentAuthToken()
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`

  let response: Response
  try {
    response = await fetch('/api/upload/confirm', {
      method: 'POST',
      headers,
      body: JSON.stringify({ kind, key, size }),
      signal: AbortSignal.timeout(15000),
    })
  } catch {
    // 网络层失败直接给出中文可读提示，避免 TypeError("Failed to fetch") 冒到气泡
    throw new Error(i18n.global.t('upload.confirmFailed'))
  }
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

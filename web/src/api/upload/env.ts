/**
 * 上传接口响应体的解包与错误文案提取。
 *
 * 后端两种形状并存（裸数据 / {code,message,data} 信封），这里统一收窄，
 * 避免每个调用点各写一遍「有没有 data 字段」。
 */

/** 调用方主动取消（AbortSignal）抛出的 AbortError，原样透传，不当作失败处理。 */
export function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError'
}

export interface Envelope<T> {
  data?: T
  message?: string
  msg?: string
  code?: number | string
}

/** 上传接口返回里的字段子集：只关心本地缓存要用的 url。 */
export interface UploadResultLike {
  url?: string
}

/**
 * 把 unwrapEnvelope 的结果收窄成 UploadResultLike。
 * 响应体可能不是对象（纯文本、null），这里统一给出一个可安全取字段的视图。
 */
export function asUploadResult<T>(body: T): UploadResultLike {
  if (body && typeof body === 'object') return body as UploadResultLike
  return {}
}

export function unwrapEnvelope<T>(text: string): T {
  if (!text) {
    // SAFETY: 空响应体没有可解析内容，调用方（runTrackedUpload）随后只用
    // asUploadResult 取 url，undefined 对它等价于空对象。泛型 T 由调用方声明。
    return undefined as unknown as T
  }
  let payload: unknown
  try {
    payload = JSON.parse(text)
  } catch {
    // SAFETY: 非 JSON 响应体时后端把结果当纯文本返回，调用方声明的 T 就是 string。
    return text as unknown as T
  }
  if (payload && typeof payload === 'object') {
    const envelope = payload as Envelope<T>
    const looksWrapped =
      'data' in envelope && ('code' in envelope || 'message' in envelope || 'msg' in envelope)
    // SAFETY: 已确认带 data/code|message 的信封形状，data 即调用方声明的 T；
    // 缺 data 时返回 undefined，与裸数据分支的语义一致。
    if (looksWrapped) return envelope.data as T
  }
  // SAFETY: 非信封的 JSON 对象/数组就是裸数据，按调用方声明的 T 透出。
  return payload as T
}

export function errorMessageOf(text: string, status: number): string {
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
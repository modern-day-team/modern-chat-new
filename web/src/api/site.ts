import { ApiError, http, rawFetch } from '@/core/network/http'
import type { SiteConfig, VersionInfo } from './types'

/** 站点公开信息（登录页也用，不需要 token） */
export const siteApi = {
  get: () => http.get<SiteConfig>('/site'),
  /**
   * 带 If-None-Match 的轮询：服务端命中 ETag 时返回 304（无响应体）。
   * 每 30 秒一次的站点配置检查因此不必反复传输同一份 JSON；
   * 304 保留内存中的配置对象引用，也不会触发订阅方重算。
   */
  getWithEtag: async (
    etag: string,
  ): Promise<
    { notModified: true; etag: string } | { notModified: false; config: SiteConfig; etag: string }
  > => {
    const res = await rawFetch('/api/site', {
      headers: etag ? { 'If-None-Match': etag } : {},
    })
    if (res.status === 304) return { notModified: true, etag }
    if (!res.ok) throw new ApiError(res.status, `请求失败（${res.status}）`)
    const raw = await res.text()
    let data: unknown
    try {
      data = raw ? JSON.parse(raw) : null
    } catch {
      throw new ApiError(502, '服务返回了无法解析的响应')
    }
    if (!data || typeof data !== 'object') {
      throw new ApiError(502, '服务返回了非对象响应')
    }
    return { notModified: false, config: data as SiteConfig, etag: res.headers.get('ETag') ?? '' }
  },
}

export const systemApi = {
  /** 当前构建版本（免鉴权，用于核对升级是否生效） */
  version: () => http.get<VersionInfo>('/version'),
}

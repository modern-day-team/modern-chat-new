import { version as appVersion } from '../../package.json'

const DEVICE_ID_KEY = 'mc_device_id'

/** 客户端标识：服务端据此在会话列表里区分 Web / 桌面 / 移动端。 */
export interface ClientIdentity {
  platform: 'web'
  clientType: string
  appVersion: string
}

/**
 * 浏览器 profile 内持久设备 ID：让「Chrome | Windows」相同的两台设备不再合并成一个会话。
 * 隐私模式禁用 localStorage 时退回空串，后端按平台 + UA 生成稳定指纹。
 */
export function getDeviceId(): string {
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
    return ''
  }
}

/** 从 UA 解析简洁客户端标签，供设置页「登录设备」直接展示。 */
export function detectClientType(ua = typeof navigator === 'undefined' ? '' : navigator.userAgent): string {
  if (!ua) return 'browser'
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
 * Web 端上报解析后的浏览器 + 系统，旧会话中的 browser 仍按「网页」展示。
 * 同时供 REST（经 configureHttpDeps 注入请求头）与 WS 握手查询参数使用。
 */
export const CLIENT_IDENTITY: ClientIdentity = {
  platform: 'web',
  clientType: detectClientType(),
  appVersion,
}

/** REST 传输层使用的客户端标识请求头，由 main.ts 启动时注入给 core/network/http。 */
export function clientRequestHeaders(identity: ClientIdentity = CLIENT_IDENTITY): Record<string, string> {
  return {
    'X-Client-Platform': identity.platform,
    'X-Client-Type': identity.clientType,
    'X-Client-Version': identity.appVersion,
    'X-Client-Device-ID': getDeviceId(),
  }
}

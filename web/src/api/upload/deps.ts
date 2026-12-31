/**
 * 上传层对应用能力的注入点。
 *
 * 依赖方向恒为「应用 → 内核」：core/ 不能静态引用 stores / composables / i18n，
 * 否则内核会被上层状态绑死并形成循环依赖（旧的 tracked.ts → stores/site → endpoints → http → upload）。
 * 这三项由应用启动时（main.ts）通过 configureUploadDeps 注入；
 * 未注入时使用与中文词条一致的默认值，测试与独立调用方无需再 mock 应用层模块。
 */

export type UploadMessageKey =
  | 'upload.directFailed'
  | 'upload.directNetworkFailed'
  | 'upload.confirmFailed'
  | 'upload.timeout'
  | 'upload.networkFailed'

export interface UploadDeps {
  /** 直传失败且站点未开启中转时，是否允许回退服务器 multipart 中转（保守默认 false） */
  relayFallback: () => boolean
  /** 上传层文案：默认返回中文兜底，应用装配时注入 i18n 的 t */
  translate: (key: UploadMessageKey) => string
  /** 上传成功后的本地 Blob 缓存写入（失败必须静默，不影响上传结果） */
  cacheBlob: (url: string, blob: Blob) => void | Promise<void>
}

const DEFAULT_MESSAGES: Record<UploadMessageKey, string> = {
  'upload.directFailed': '直传对象存储失败，且当前未开启服务器中转',
  'upload.directNetworkFailed':
    '直传对象存储失败：上传地址无法连接，请检查加速域名与对象存储的跨域（CORS）配置',
  'upload.confirmFailed': '直传校验失败，文件可能未成功写入对象存储',
  'upload.timeout': '上传超时，请检查网络后重试',
  'upload.networkFailed': '网络错误，上传失败',
}

let deps: UploadDeps = {
  relayFallback: () => false,
  translate: key => DEFAULT_MESSAGES[key],
  cacheBlob: () => {},
}

export function configureUploadDeps(next: Partial<UploadDeps>): void {
  deps = { ...deps, ...next }
}

export function uploadDeps(): UploadDeps {
  return deps
}

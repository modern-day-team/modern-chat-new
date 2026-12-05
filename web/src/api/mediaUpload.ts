import { runTrackedUpload } from './uploadWithProgress'

export { uploadTasks, cancelUpload, retryUpload, dismissUpload, setAuthTokenProvider } from './uploadWithProgress'

/** 媒体上传接口（与 mediaApi.upload 同源，但不依赖网络层，便于单元测试）。 */
export const MEDIA_UPLOAD_PATH = '/upload'

export type PresignableKind = 'image' | 'audio' | 'sticker' | 'file' | 'video'

/**
 * 直传优先的媒体上传入口。
 *
 * 图片/文件会先尝试预签名直传，对象存储不支持时自动回退 multipart，
 * 整个过程都会在上传卡片里显示真实进度。
 */
export function uploadMediaTracked<T>(
  kind: PresignableKind,
  blob: Blob,
  name = 'upload',
): Promise<T> {
  return runTrackedUpload<T>({
    path: `${MEDIA_UPLOAD_PATH}?kind=${kind}`,
    base: '/api',
    blob,
    name,
    kind,
    contentType: blob.type,
  })
}
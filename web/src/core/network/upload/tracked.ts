/**
 * 上传主流程：建卡片 → 直传或 multipart 中转 → 更新进度 → 返回接口体。
 *
 * 所有可直传类型（图片/音频/贴纸/文件/视频）优先由浏览器直传对象存储，不经过业务服务器；
 * 直传失败时是否回退服务器 multipart 中转由站点开关 uploadRelayFallback 控制：开启才回退，
 * 关闭则抛出可读错误（绝不静默中转）。本地磁盘存储（supported=false）仍按现状走 multipart。
 */
import { reactive } from 'vue'

import { cacheUploadedBlob } from '@/composables/uploadCache'
import { i18n } from '@/i18n'
import { useSiteStore } from '@/stores/site'

import { asUploadResult, errorMessageOf, unwrapEnvelope } from './env'
import {
  confirmUpload,
  PRESIGNABLE_KINDS,
  postToPresigned,
  putToPresigned,
  requestPresign,
  type PresignResponse,
} from './presign'
import { acquireUploadSlot, currentAuthToken, nextId, removeTask, runtimes, type UploadTask, uploadTasks } from './task'
import { uploadWithProgress } from './xhr'

/** 读取站点「直传失败是否允许服务器中转」开关；读不到时按保守默认 false（不回退）。 */
function relayFallbackEnabled(): boolean {
  try {
    return useSiteStore().config.uploadRelayFallback === true
  } catch {
    // 无激活 pinia（如个别独立调用方）时保守回退为 false。
    return false
  }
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
              // SAFETY: 上传接口的返回体是 {url,size,kind}，调用方声明的 T 就是它；
              // 泛型在 http.ts 由调用点固定为上传结果的形状。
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
              // SAFETY: 同上，confirm 返回 {url,size,contentType}，调用方声明的 T 就是上传结果形状。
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
    const token = currentAuthToken()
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

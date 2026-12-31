/**
 * 上传主流程：建卡片 → 直传或 multipart 中转 → 更新进度 → 返回接口体。
 *
 * 所有可直传类型（图片/音频/贴纸/文件/视频）优先由浏览器直传对象存储，不经过业务服务器；
 * 直传失败时是否回退服务器 multipart 中转由站点开关 uploadRelayFallback 控制：开启才回退，
 * 关闭则抛出可读错误（绝不静默中转）。本地磁盘存储（supported=false）仍按现状走 multipart。
 *
 * 站点开关 / 文案 / 上传缓存由 uploadDeps() 注入（见 deps.ts），本文件不 import 任何应用层模块。
 */
import { reactive } from 'vue'

import { ApiError } from '@/core/network/http'

import { uploadDeps } from './deps'
import { asUploadResult, errorMessageOf, isAbortError, unwrapEnvelope } from './env'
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
    const percent = total > 0 ? Math.min(100, Math.round((loaded / total) * 100)) : 100
    // 非上传态（已取消 / 已完成）的迟到事件直接忽略
    if (task.status !== 'uploading') return
    // 进度事件约每 50ms 一次：同一百分比内只保留首次写入（首次 loaded=0 例外，得先把已传字节显示出来），
    // 避免反复改 reactive 字段触发上传卡片无意义重渲
    if (task.loaded !== 0 && percent === task.percent) return
    task.loaded = loaded
    task.percent = percent
  }

  let cancelRequested = false
  let abortActive: (() => void) | null = null
  const abortError = () => new DOMException('The operation was aborted.', 'AbortError')

  const attempt = async (): Promise<T> => {
    const deps = uploadDeps()
    const controller = new AbortController()
    abortActive = () => controller.abort()
    if (cancelRequested) controller.abort()

    if (PRESIGNABLE_KINDS.has(input.kind)) {
      let presign: PresignResponse | null = null
      try {
        presign = await requestPresign(
          input.kind,
          input.name,
          input.blob.size,
          input.contentType ?? input.blob.type,
          controller.signal,
        )
      } catch (error) {
        // 取消与登录失效（rawFetch 已清登录态并跳转）直接上抛，不吞成「直传失败」
        if (isAbortError(error)) throw error
        if (error instanceof ApiError && error.status === 401) throw error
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
              void deps.cacheBlob(presign.publicUrl, input.blob)
              // SAFETY: 上传接口的返回体是 {url,size,kind}，调用方声明的 T 就是它；
              // 泛型在调用点固定为上传结果的形状。
              return { url: presign.publicUrl, size: input.blob.size, kind: input.kind } as unknown as T
            }
            directError = new Error(deps.translate('upload.directFailed'))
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
              const confirmed = await confirmUpload(input.kind, presign.key, input.blob.size, controller.signal)
              void deps.cacheBlob(confirmed.url, input.blob)
              // SAFETY: 同上，confirm 返回 {url,size,contentType}，调用方声明的 T 就是上传结果形状。
              return { url: confirmed.url, size: confirmed.size, kind: input.kind } as unknown as T
            }
            directError = new Error(deps.translate('upload.directFailed'))
          } else {
            // supported=true 但缺少必要字段（旧服务端/签名异常）：视为一次直传失败。
            directError = new Error(deps.translate('upload.directFailed'))
          }
        } catch (error) {
          // 取消上传不算失败，直接冒泡，避免被当成直传错误再走中转或弹提示。
          if (isAbortError(error)) throw error
          // 网络错误、签名错误、confirm 校验失败等都记录原因，交给下面按开关处理；
          // 保留原始 message（如直传网络失败的专用提示），不再统一覆盖成一句泛化文案。
          directError = error instanceof Error && error.message ? error : new Error(deps.translate('upload.directFailed'))
        }
      } else if (!presign) {
        // presign 请求本身失败（网络/500 等）：按直传失败处理，是否回退由开关决定。
        directError = new Error(deps.translate('upload.directFailed'))
      } else if (presign.supported === false && presign.reason === 'presign_failed') {
        // 已配置对象存储但签名失败：不能当成「本地存储不支持直传」静默走 multipart，
        // 否则真实原因会被中转路径的 403 文案盖住。
        directError = new Error(deps.translate('upload.directFailed'))
      }
      // presign.supported === false 且本地磁盘存储：继续走 multipart 中转，不算失败。

      if (directError && !deps.relayFallback()) {
        // 契约要求：直传失败且未开启中转时不得静默中转，必须抛出可读错误。
        const message =
          directError instanceof Error && directError.message
            ? directError.message
            : deps.translate('upload.directFailed')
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
    if (typeof uploadedUrl === 'string' && uploadedUrl) void deps.cacheBlob(uploadedUrl, input.blob)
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
            if (isAbortError(error)) {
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

/**
 * 表单/Blob 上传入口（原 core/network/http.ts 的 http.upload）。
 * 下沉到上传层是为了打破 http ↔ upload 的循环依赖：http 只做 REST 传输，不再反向 import 上传编排。
 */
export function uploadForm<T>(kind: string, file: Blob, filename = 'file'): Promise<T> {
  return runTrackedUpload<T>({
    path: `/upload?kind=${kind}`,
    base: '/api',
    blob: file,
    name: filename,
    kind,
    contentType: file.type,
  })
}

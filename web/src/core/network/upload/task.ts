/**
 * 上传任务的运行时与并发闸门。
 *
 * 这里只管「有几条上传在跑、卡片怎么取消/重试」，不关心传输协议：
 * 具体怎么发（XHR / fetch / 预签名 / multipart）在 xhr.ts、presign.ts、tracked.ts。
 */
import { reactive } from 'vue'

export interface UploadTask {
  id: string
  kind: string
  name: string
  size: number
  loaded: number
  percent: number
  status: 'uploading' | 'done' | 'error' | 'cancelled'
  error: string
}

/** 上传卡片的数据源，组件直接读这个数组。 */
export const uploadTasks = reactive<UploadTask[]>([])

export interface UploadRuntime {
  retry: () => void
  abort: () => void
  timer?: ReturnType<typeof setTimeout>
}

/** 正在跑/排队的任务运行时（tracked.ts 写入，卡片操作按钮读）。 */
export const runtimes = new Map<string, UploadRuntime>()

let authTokenProvider: () => string | null = () => null

/** 由 core/network/http.ts 注入，避免 api 层反向依赖网络层。 */
export function setAuthTokenProvider(fn: () => string | null) {
  authTokenProvider = fn
}

/** 取当前 Bearer token（未注入时返回 null，上传请求就不带 Authorization）。 */
export function currentAuthToken(): string | null {
  return authTokenProvider()
}

// 全局上传并发上限：一次选多文件或快速切换上传类型时，不能让浏览器同时打开几十条 XHR。
const MAX_CONCURRENT_UPLOADS = 3
let activeUploads = 0
const uploadQueue: Array<() => void> = []

export function acquireUploadSlot(): Promise<() => void> {
  const release = () => {
    activeUploads -= 1
    uploadQueue.shift()?.()
  }
  if (activeUploads < MAX_CONCURRENT_UPLOADS) {
    activeUploads += 1
    return Promise.resolve(release)
  }
  return new Promise((resolve) => {
    uploadQueue.push(() => {
      activeUploads += 1
      resolve(release)
    })
  })
}

export function nextId(): string {
  return `u${Date.now().toString(36)}${Math.random().toString(36).slice(2, 7)}`
}

export function removeTask(id: string) {
  const index = uploadTasks.findIndex(t => t.id === id)
  if (index >= 0) uploadTasks.splice(index, 1)
  const runtime = runtimes.get(id)
  // 排队中或进行中的任务被移除时一并取消，避免队列回调之后再真正发起上传。
  if (runtime?.abort) runtime.abort()
  if (runtime?.timer) clearTimeout(runtime.timer)
  runtimes.delete(id)
}

export function cancelUpload(id: string) {
  const runtime = runtimes.get(id)
  const task = uploadTasks.find(t => t.id === id)
  if (!runtime || !task) return
  runtime.abort()
  task.status = 'cancelled'
  task.error = ''
  runtime.timer = setTimeout(() => removeTask(id), 3000)
}

export function retryUpload(id: string) {
  const runtime = runtimes.get(id)
  const task = uploadTasks.find(t => t.id === id)
  if (!runtime || !task) return
  if (runtime.timer) {
    clearTimeout(runtime.timer)
    runtime.timer = undefined
  }
  task.status = 'uploading'
  task.error = ''
  task.loaded = 0
  task.percent = 0
  runtime.retry()
}

export function dismissUpload(id: string) {
  removeTask(id)
}

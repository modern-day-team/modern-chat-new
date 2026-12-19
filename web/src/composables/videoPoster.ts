/** 从视频元素或视频地址抽取一张缩略首帧。临时 <video>/<canvas> 用完即释放。 */
export interface CaptureVideoPosterOptions {
  signal?: AbortSignal
  maxWidth?: number
  maxHeight?: number
  quality?: number
  timeoutMs?: number
}

export interface PosterFrameSize {
  width: number
  height: number
}

/** Keep thumbnails small: a poster is only a preview until the real player is opened. */
export function getPosterFrameSize(videoWidth: number, videoHeight: number, maxWidth = 640, maxHeight = 360): PosterFrameSize | null {
  if (!Number.isFinite(videoWidth) || !Number.isFinite(videoHeight) || videoWidth <= 0 || videoHeight <= 0) return null
  const scale = Math.min(1, maxWidth / videoWidth, maxHeight / videoHeight)
  return { width: Math.max(1, Math.round(videoWidth * scale)), height: Math.max(1, Math.round(videoHeight * scale)) }
}

function abortError(): DOMException {
  return new DOMException('Aborted', 'AbortError')
}

/**
 * 临时创建 <video>（不插入可见页面）解码第一帧，画进临时 canvas，再全部销毁。
 * 页面只留下这块很小的图片数据；视频源不会因为离开自动加载流程而重新下载。
 * 调用方拿到 Blob 后自行生成本地 URL，并在组件卸载/切换时 revoke。
 */
export function captureVideoPoster(src: string, options: CaptureVideoPosterOptions = {}): Promise<Blob> {
  const { signal, maxWidth = 640, maxHeight = 360, quality = 0.72, timeoutMs = 15000 } = options
  return new Promise<Blob>((resolve, reject) => {
    if (signal?.aborted) { reject(abortError()); return }
    if (typeof document === 'undefined') { reject(new Error('document is unavailable')); return }

    const video = document.createElement('video')
    let settled = false
    let drawing = false
    const timerRef: { current: ReturnType<typeof setTimeout> | undefined } = { current: undefined }
    let canvas: HTMLCanvasElement | null = null

    const abort = () => finish(abortError())
    const finish = (error?: unknown, blob?: Blob) => {
      if (settled) return
      settled = true
      if (timerRef.current !== undefined) clearTimeout(timerRef.current)
      signal?.removeEventListener('abort', abort)
      video.removeEventListener('loadedmetadata', onMeta)
      video.removeEventListener('loadeddata', draw)
      video.removeEventListener('seeked', draw)
      video.removeEventListener('error', onError)
      video.pause()
      video.removeAttribute('src')
      video.load()
      video.remove()
      if (canvas) { canvas.width = 1; canvas.height = 1; canvas = null }
      if (error) reject(error)
      else if (blob) resolve(blob)
      else reject(new Error('empty video frame'))
    }
    const onError = () => finish(new Error('video first-frame load failed'))
    const onMeta = () => {
      if (video.currentTime === 0 && Number.isFinite(video.duration) && video.duration > 0) {
        try { video.currentTime = Math.min(0.01, video.duration / 2) } catch { /* decode still goes on via loadeddata */ }
      }
    }
    const draw = () => {
      if (settled || drawing) return
      const size = getPosterFrameSize(video.videoWidth, video.videoHeight, maxWidth, maxHeight)
      if (!size) return
      drawing = true
      try {
        canvas = document.createElement('canvas')
        canvas.width = size.width
        canvas.height = size.height
        const ctx = canvas.getContext('2d')
        if (!ctx) { finish(new Error('2d context is unavailable')); return }
        ctx.drawImage(video, 0, 0, size.width, size.height)
        canvas.toBlob((blob) => finish(blob ? undefined : new Error('empty poster blob'), blob ?? undefined), 'image/jpeg', quality)
      } catch (error) { finish(error) }
    }
    timerRef.current = setTimeout(() => finish(new Error('video first-frame timeout')), timeoutMs)
    signal?.addEventListener('abort', abort, { once: true })
    video.addEventListener('loadedmetadata', onMeta)
    video.addEventListener('loadeddata', draw)
    video.addEventListener('seeked', draw)
    video.addEventListener('error', onError)
    video.muted = true
    video.playsInline = true
    video.preload = 'auto'
    try {
      if (new URL(src, window.location.href).origin !== window.location.origin) video.crossOrigin = 'anonymous'
    } catch { /* invalid URL is handled by the video error event */ }
    video.style.position = 'fixed'
    video.style.left = '-99999px'
    video.style.top = '0'
    video.style.width = '1px'
    video.style.height = '1px'
    video.style.opacity = '0'
    video.style.pointerEvents = 'none'
    document.body.appendChild(video)
    video.src = src
    video.load()
  })
}

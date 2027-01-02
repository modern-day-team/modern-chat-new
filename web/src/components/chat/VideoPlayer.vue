<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { MessagePlugin } from '@/components/ui/feedback'
import { useAppI18n } from '@/composables/useAppI18n'
import { exceedsAutoLoadLimit } from '@/config/videoPreference'
import { usePrefsStore } from '@/stores/prefs'
import { uploadApi } from '@/api'
import { acquireVideoMetaSlot } from '@/composables/videoMetaQueue'

/**
 * 现代视频播放器。
 *
 * 与原生 <video controls> 的区别：
 * - 自绘控制条（播放/暂停、进度与缓冲、时长、静音、下载、全屏），与站内 UI 同一套设计语言；
 * - 去掉浏览器原生控制条后，截图里压在视频上的「下载此媒体」浮层随之消失，
 *   下载改由控制条上的站内按钮完成（fetch → blob → a[download]，跨域对象存储同样可用）；
 * - 仍然按需加载：未点击前不绑定 src（零请求），16:9 占位不随列表跳动；
 * - 播放中无操作 2.6s 自动隐藏控制条，鼠标移动 / 键盘操作重新唤出。
 */
const props = withDefaults(
  defineProps<{
    src: string
    /** 原消息地址：区别于发送端本地 blob: 缓存地址，供自动加载确认远端大小。 */
    sourceUrl?: string
    autoLoadBytes?: number
    /** 打开即激活播放（弹层播放器用），跳过封面态。 */
    startActivated?: boolean
  }>(),
  { sourceUrl: '', autoLoadBytes: undefined, startActivated: false },
)
const { t } = useAppI18n()
const prefs = usePrefsStore()
const emit = defineEmits<{ (e: 'unsupported'): void }>()

const autoLoadPending = ref(false)
const autoLoading = ref(false)
let activeCheck: AbortController | null = null
let releaseMeta: (() => void) | null = null

function cancelAutoPrepare() {
  autoLoadPending.value = false
  activeCheck?.abort()
  activeCheck = null
  releaseMeta?.()
  releaseMeta = null
  autoLoading.value = false
}

/** 未自动加载时重新开放手动加载；手动播放、已加载/失败及主动关闭不因偏好变化而中断。 */
function loadAutomatically() {
  if (document.visibilityState !== 'visible' || autoLoadPending.value || autoLoading.value) return
  if (!prefs.videoAutoLoad.enabled) return
  if (props.autoLoadBytes != null && exceedsAutoLoadLimit(prefs.videoAutoLoad, props.autoLoadBytes)) return
  autoLoadPending.value = true
}

function reevaluateAutoLoad() {
  cancelAutoPrepare()
  loadAutomatically()
}
watch(() => prefs.videoAutoLoad.maxMB, reevaluateAutoLoad)
watch(() => prefs.videoAutoLoad.enabled, reevaluateAutoLoad)
watch(() => props.autoLoadBytes, reevaluateAutoLoad)
watch([() => props.src, () => props.sourceUrl], ([src, source], [previousSrc, previousSource]) => {
  cancelAutoPrepare()
  playGeneration += 1
  // 发送端本地缓存命中时，src 会从同一消息的远端地址换成 blob: 别名。
  // 这是同一媒体换了更近的读源，不是换了一个视频：保留已加载/播放状态。
  if (
    source &&
    source === previousSource &&
    src !== source &&
    src.startsWith('blob:') &&
    src !== previousSrc
  ) {
    if (
      !activated.value &&
      !failed.value &&
      prefs.videoAutoLoad.enabled &&
      (props.autoLoadBytes == null || !exceedsAutoLoadLimit(prefs.videoAutoLoad, props.autoLoadBytes))
    ) {
      activate(false)
    }
    return
  }
  activated.value = false
  failed.value = false
  current.value = 0
  duration.value = 0
  bufferedEnd.value = 0
  waiting.value = false
  loadAutomatically()
})

function isSameOriginMediaUrl(target: string): boolean {
  try {
    const resolved = new URL(target, window.location.href)
    return resolved.origin === window.location.origin && (resolved.protocol === 'http:' || resolved.protocol === 'https:')
  } catch {
    return false
  }
}

async function requestMediaSize(target: string, signal: AbortSignal): Promise<number | null> {
  try {
    if (isSameOriginMediaUrl(target)) {
      const response = await fetch(target, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store', signal })
      const length = Number(response.headers.get('content-length'))
      if (response.ok && response.headers.get('content-length') !== null && Number.isFinite(length) && length > 0) return length
      return null
    }
    // 对象存储的 CORS 常不暴露 Content-Length；由已鉴权的后端代查大小，不拉媒体正文。
    const result = await uploadApi.meta(target, signal)
    return Number.isFinite(result.size) && result.size > 0 ? result.size : null
  } catch {
    return null
  }
}

/**
 * 无尺寸时先证明大小再加载，任一失败都保留手动播放。
 * 若有上传前已确认的大小，则以该字节数直接决定，不因切换阈值重新下载大视频。
 */
async function prepareAutomatically() {
  const token = props.src
  if (activeCheck || autoLoading.value || activated.value || failed.value) return
  autoLoadPending.value = false
  if (document.visibilityState !== 'visible' || !prefs.videoAutoLoad.enabled) return
  if (props.autoLoadBytes != null && exceedsAutoLoadLimit(prefs.videoAutoLoad, props.autoLoadBytes)) return
  const confirmedSize = props.autoLoadBytes
  let measuredSize = confirmedSize != null && confirmedSize > 0 ? confirmedSize : null
  let abortedCheck = false
  if (confirmedSize == null) {
    const controller = new AbortController()
    activeCheck = controller
    const queued = acquireVideoMetaSlot(controller.signal)
    releaseMeta = queued.cancel
    let timeout: number | undefined
    try {
      await queued.ready
      autoLoading.value = true
      if (controller.signal.aborted) return
      timeout = window.setTimeout(() => controller.abort(), 10_000)
      measuredSize = await requestMediaSize(props.sourceUrl || props.src, controller.signal)
    } catch {
      // 排队或探测途中被中止（卸载/隐藏/切换地址）：静默退出，不抛出未处理的 AbortError 拒绝。
      return
    } finally {
      abortedCheck = controller.signal.aborted
      if (timeout !== undefined) window.clearTimeout(timeout)
      queued.cancel()
      if (releaseMeta === queued.cancel) releaseMeta = null
      if (activeCheck === controller) {
        activeCheck = null
        autoLoading.value = false
      }
    }
  }
  // 探测已返回但途中被取消（如卸载时请求恰好完成）：已中止的实例不再自动激活播放。
  if (abortedCheck || props.src !== token || failed.value) return
  if (!prefs.videoAutoLoad.enabled || (measuredSize != null && exceedsAutoLoadLimit(prefs.videoAutoLoad, measuredSize))) return
  if (
    measuredSize != null &&
    document.visibilityState === 'visible' &&
    !activated.value &&
    !exceedsAutoLoadLimit(prefs.videoAutoLoad, measuredSize)
  ) {
    activate(false)
  }
}

const onPageVisibility = () => {
  if (document.visibilityState === 'visible') loadAutomatically()
  else cancelAutoPrepare()
}

/**
 * 解码失败（code 3）或容器/编码不被支持（code 4）时通知上层：
 * 例如设备/浏览器没有 HEVC 解码能力，上层据此降级为文件展示。
 * code 1/2 是中止或网络错误，保留原有的重试界面，不误报为编码不支持。
 */
function onVideoError() {
  failed.value = true
  const code = videoEl.value?.error?.code
  if (code === 3 || code === 4) emit('unsupported')
}

const wrapEl = ref<HTMLElement | null>(null)
const videoEl = ref<HTMLVideoElement | null>(null)
const trackEl = ref<HTMLElement | null>(null)

/** 是否已绑定 src（未激活时整个组件零网络请求） */
const activated = ref(false)
const failed = ref(false)
let playGeneration = 0
const playing = ref(false)
/** 正在缓冲（等待下一帧数据） */
const waiting = ref(false)
const current = ref(0)
const duration = ref(0)
/** 已缓冲到的位置（秒） */
const bufferedEnd = ref(0)
const muted = ref(false)
const volume = ref(100)
const controlsVisible = ref(true)
const scrubbing = ref(false)
const isFullscreen = ref(false)
const downloading = ref(false)

/** 控制条自动隐藏的延时 */
const HIDE_DELAY = 2600
let hideTimer: ReturnType<typeof setTimeout> | undefined

const progress = computed(() => (duration.value > 0 ? current.value / duration.value : 0))
const bufferedProgress = computed(() => (duration.value > 0 ? bufferedEnd.value / duration.value : 0))

function formatTime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return '00:00'
  const s = Math.floor(sec % 60)
  const m = Math.floor(sec / 60) % 60
  const h = Math.floor(sec / 3600)
  const ss = String(s).padStart(2, '0')
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${ss}`
  return `${m}:${ss}`
}

/** 显示控制条并重置自动隐藏计时 */
function showControls() {
  controlsVisible.value = true
  if (hideTimer) clearTimeout(hideTimer)
  if (playing.value && !scrubbing.value) {
    hideTimer = setTimeout(() => {
      controlsVisible.value = false
    }, HIDE_DELAY)
  }
}

function hideControlsNow() {
  if (hideTimer) clearTimeout(hideTimer)
  if (playing.value) controlsVisible.value = false
}

/** 首次交互或自动加载：绑定 src；仅点击时自动播放。 */
function activate(withSound = true) {
  if (activated.value || failed.value) return
  activated.value = true
  const pendingPlay = ++playGeneration
  autoLoadPending.value = false
  failed.value = false
  if (!withSound) return
  // 下一帧再 play：等 src 绑定完成；离开页面/更换源后不再启动旧媒体。
  requestAnimationFrame(() => {
    if (pendingPlay === playGeneration && activated.value && !failed.value) {
      void videoEl.value?.play().catch(() => undefined)
    }
  })
}

function toggle() {
  const v = videoEl.value
  if (!v) return
  if (!activated.value) {
    activate(true)
    return
  }
  if (v.paused) void v.play().catch(() => undefined)
  else v.pause()
}

function retry() {
  failed.value = false
  playGeneration += 1
  activated.value = false
  current.value = 0
  duration.value = 0
  requestAnimationFrame(() => activate(true))
}

function toggleMute() {
  const v = videoEl.value
  if (!v) return
  muted.value = !muted.value
  v.muted = muted.value
}

/** 音量滑杆 0-100：拖动时立即生效并解除静音（拖到 0 视为静音）。 */
function onVolumeInput(event: Event) {
  const value = Number((event.target as HTMLInputElement).value)
  if (!Number.isFinite(value)) return
  setVolume(value)
}

function setVolume(percent: number) {
  const v = videoEl.value
  const clamped = Math.min(100, Math.max(0, Math.round(percent)))
  volume.value = clamped
  if (v) {
    v.volume = clamped / 100
    v.muted = clamped === 0
  }
  muted.value = clamped === 0
}

async function toggleFullscreen() {
  const el = wrapEl.value
  if (!el) return
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await el.requestFullscreen()
  } catch {
    // 部分环境（移动端 WebView / 无用户手势）不允许全屏，忽略即可
  }
}

function onFullscreenChange() {
  isFullscreen.value = document.fullscreenElement === wrapEl.value
}

/**
 * 下载：优先 fetch 取 blob（同图片保存逻辑）。
 * 跨域对象存储未开放 CORS 时 fetch 必然失败，此时回退到原生链接下载/新窗口打开，
 * 不能因为拿不到 blob 就让「下载」按钮彻底不可用。
 */
async function download() {
  if (downloading.value) return
  downloading.value = true
  try {
    const res = await fetch(props.src)
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const blob = await res.blob()
    const ext = /\.(\w{2,5})(?:\?|$)/.exec(props.src)?.[1] ?? 'mp4'
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `video.${ext}`
    document.body.appendChild(a)
    a.click()
    a.remove()
    // 立刻 revoke 会让部分浏览器下载中断（见 composables/download.ts 同款处理）。
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
    void MessagePlugin.success(t('message.videoSaved'))
  } catch (e) {
    // 细节只进控制台，界面只给本地化文案，不回显底层英文异常
    console.error('video download failed', e)
    const a = document.createElement('a')
    a.href = props.src
    a.download = ''
    a.target = '_blank'
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    a.remove()
    void MessagePlugin.error(t('message.videoSaveFailed'))
  } finally {
    downloading.value = false
  }
}

function ratioFromEvent(e: PointerEvent): number {
  const track = trackEl.value
  if (!track) return 0
  const rect = track.getBoundingClientRect()
  if (rect.width <= 0) return 0
  return Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width))
}

function onScrubStart(e: PointerEvent) {
  const v = videoEl.value
  if (!v || duration.value <= 0) return
  scrubbing.value = true
  try {
    trackEl.value?.setPointerCapture(e.pointerId)
  } catch {
    // 某些浏览器在指针已释放时会抛错，忽略
  }
  current.value = ratioFromEvent(e) * duration.value
  showControls()
}

function onScrubMove(e: PointerEvent) {
  if (!scrubbing.value || duration.value <= 0) return
  current.value = ratioFromEvent(e) * duration.value
}

function onScrubEnd(e: PointerEvent) {
  if (!scrubbing.value) return
  scrubbing.value = false
  const v = videoEl.value
  if (v && duration.value > 0) v.currentTime = current.value
  try {
    trackEl.value?.releasePointerCapture(e.pointerId)
  } catch {
    // 同上
  }
  showControls()
}

function seekBy(delta: number) {
  const v = videoEl.value
  if (!v || duration.value <= 0) return
  v.currentTime = Math.min(duration.value, Math.max(0, v.currentTime + delta))
  current.value = v.currentTime
}

function onKeydown(e: KeyboardEvent) {
  switch (e.key) {
    case ' ':
    case 'k':
    case 'K':
      e.preventDefault()
      toggle()
      break
    case 'm':
    case 'M':
      e.preventDefault()
      toggleMute()
      break
    case 'f':
    case 'F':
      e.preventDefault()
      void toggleFullscreen()
      break
    case 'ArrowRight':
      e.preventDefault()
      seekBy(5)
      break
    case 'ArrowLeft':
      e.preventDefault()
      seekBy(-5)
      break
    default:
      return
  }
  showControls()
}

function onLoadedMeta() {
  const v = videoEl.value
  if (!v) return
  duration.value = Number.isFinite(v.duration) ? v.duration : 0
  // 媒体就绪后同步用户设定的音量/静音状态（换源后也保持同一档位）。
  v.volume = volume.value / 100
  v.muted = muted.value
  // 不自动播放时，部分 Chrome/Android 只加载元数据，画布会停在黑帧；
  // 轻跳到首帧附近的可解码位置，复用浏览器自身绘制，不额外下载海报。
  if (!playing.value && v.currentTime === 0 && Number.isFinite(v.duration) && v.duration > 0) {
    try {
      v.currentTime = Math.min(0.01, v.duration / 2)
    } catch {
      /* 元数据刚就绪的个别 WebView 还不接受 seek，保留占位即可 */
    }
  }
}

function onTimeUpdate() {
  const v = videoEl.value
  if (!v || scrubbing.value) return
  current.value = v.currentTime
}

function onProgress() {
  const v = videoEl.value
  if (!v || !v.buffered.length) return
  bufferedEnd.value = v.buffered.end(v.buffered.length - 1)
}

function onPlay() {
  playing.value = true
  waiting.value = false
  showControls()
}

function onPause() {
  playing.value = false
  if (hideTimer) clearTimeout(hideTimer)
  controlsVisible.value = true
}

function onEnded() {
  playing.value = false
  current.value = duration.value
  controlsVisible.value = true
}

onMounted(() => {
  document.addEventListener('fullscreenchange', onFullscreenChange)
  document.addEventListener('visibilitychange', onPageVisibility)
  if (props.startActivated) activate(true)
  else loadAutomatically()
})

onBeforeUnmount(() => {
  cancelAutoPrepare()
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  document.removeEventListener('visibilitychange', onPageVisibility)
  if (hideTimer) clearTimeout(hideTimer)
})

watch(autoLoadPending, (pending) => {
  if (pending) void prepareAutomatically()
})
</script>

<template>
  <div
    ref="wrapEl"
    class="mc-video"
    :class="{ 'is-playing': playing, 'is-controls-hidden': !controlsVisible }"
    tabindex="0"
    role="group"
    @keydown="onKeydown"
    @pointermove="showControls"
    @pointerleave="hideControlsNow"
    @click="toggle"
    @dblclick.stop="toggleFullscreen"
  >
    <video
      ref="videoEl"
      class="mc-video__media"
      :src="activated ? props.src : undefined"
      playsinline
      :preload="activated ? 'auto' : 'none'"
      @loadedmetadata="onLoadedMeta"
      @timeupdate="onTimeUpdate"
      @progress="onProgress"
      @play="onPlay"
      @pause="onPause"
      @ended="onEnded"
      @waiting="waiting = true"
      @playing="waiting = false"
      @canplay="waiting = false"
      @error="onVideoError"
    />

    <!-- 未激活：封面 + 播放按钮（点击后才发请求） -->
    <button
      v-if="!activated && !failed"
      type="button"
      class="mc-video__cover"
      :aria-label="t('message.videoPlay')"
      @click.stop="activate(true)"
    >
      <span class="mc-video__cover-play" aria-hidden="true">
        <svg width="20" height="20" viewBox="0 0 24 24">
          <path d="M8 5.5v13l11-6.5z" fill="currentColor" />
        </svg>
      </span>
      <span class="mc-video__cover-hint">{{ t('message.videoLoadHint') }}</span>
    </button>

    <!-- 缓冲中 -->
    <button
      v-else-if="autoLoading"
      type="button"
      class="mc-video__cover"
      :aria-label="t('message.videoPlay')"
      @click.stop="activate(true)"
    >
      <span class="mc-video__cover-hint">{{ t('common.loading') }}</span>
    </button>

    <span v-else-if="waiting && !failed" class="mc-video__spinner" aria-hidden="true" />

    <!-- 播放失败 -->
    <div v-if="failed" class="mc-video__error">
      <span>{{ t('message.videoLoadFailed') }}</span>
      <button type="button" class="mc-video__retry" @click.stop="retry">
        {{ t('message.videoRetry') }}
      </button>
    </div>

    <!-- 暂停时的中央播放键 -->
    <button
      v-else-if="activated && !playing"
      type="button"
      class="mc-video__center"
      :aria-label="t('message.videoPlay')"
      @click.stop="toggle"
    >
      <svg width="22" height="22" viewBox="0 0 24 24" aria-hidden="true">
        <path d="M8 5.5v13l11-6.5z" fill="currentColor" />
      </svg>
    </button>

    <!-- 控制条 -->
    <div v-if="activated && !failed" class="mc-video__controls" @click.stop>
      <button
        type="button"
        class="mc-video__btn"
        :aria-label="playing ? t('message.videoPause') : t('message.videoPlay')"
        @click="toggle"
      >
        <svg v-if="!playing" width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M8 5.5v13l11-6.5z" fill="currentColor" />
        </svg>
        <svg v-else width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <rect x="7" y="5.5" width="3.6" height="13" rx="1.2" fill="currentColor" />
          <rect x="13.4" y="5.5" width="3.6" height="13" rx="1.2" fill="currentColor" />
        </svg>
      </button>

      <span class="mc-video__time num">{{ formatTime(current) }} / {{ formatTime(duration) }}</span>

      <div
        ref="trackEl"
        class="mc-video__track"
        role="slider"
        :aria-valuenow="Math.round(progress * 100)"
        aria-valuemin="0"
        aria-valuemax="100"
        @pointerdown="onScrubStart"
        @pointermove="onScrubMove"
        @pointerup="onScrubEnd"
        @pointercancel="onScrubEnd"
      >
        <span class="mc-video__track-bg" />
        <span class="mc-video__track-buffer" :style="{ transform: `scaleX(${bufferedProgress})` }" />
        <span class="mc-video__track-play" :style="{ transform: `scaleX(${progress})` }" />
      </div>

      <button
        type="button"
        class="mc-video__btn"
        :aria-label="muted ? t('message.videoUnmute') : t('message.videoMute')"
        @click="toggleMute"
      >
        <svg v-if="!muted" width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M4 9.5h3.2L12 5.4v13.2L7.2 14.5H4z" fill="currentColor" />
          <path
            d="M15.2 9.1a4 4 0 0 1 0 5.8M17.6 6.8a7.3 7.3 0 0 1 0 10.4"
            fill="none"
            stroke="currentColor"
            stroke-width="1.7"
            stroke-linecap="round"
          />
        </svg>
        <svg v-else width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M4 9.5h3.2L12 5.4v13.2L7.2 14.5H4z" fill="currentColor" />
          <path
            d="M15.4 9.6l5 4.8M20.4 9.6l-5 4.8"
            fill="none"
            stroke="currentColor"
            stroke-width="1.7"
            stroke-linecap="round"
          />
        </svg>
      </button>

        <div class="mc-video__volume">
          <input
            type="range"
            class="mc-video__volume-range"
            min="0"
            max="100"
            step="1"
            :value="volume"
            :aria-label="t('message.videoVolume')"
            :title="t('message.videoVolume')"
            :style="{ '--mc-video-volume': `${volume}%` }"
            @input="onVolumeInput"
          />
          <span class="mc-video__volume-value num">{{ volume }}</span>
        </div>

      <button
        type="button"
        class="mc-video__btn"
        :aria-label="t('message.videoDownload')"
        :disabled="downloading"
        @click="download"
      >
        <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path
            d="M12 4v9.5M12 13.5L8.4 9.9M12 13.5l3.6-3.6M5 17.5v1a1.5 1.5 0 0 0 1.5 1.5h11a1.5 1.5 0 0 0 1.5-1.5v-1"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
      </button>

      <button
        type="button"
        class="mc-video__btn"
        :aria-label="isFullscreen ? t('message.videoExitFullscreen') : t('message.videoFullscreen')"
        @click="toggleFullscreen"
      >
        <svg v-if="!isFullscreen" width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path
            d="M4.5 9V4.5H9M15 4.5h4.5V9M19.5 15v4.5H15M9 19.5H4.5V15"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        <svg v-else width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <path
            d="M9 4.5V9H4.5M19.5 9H15V4.5M15 19.5V15h4.5M4.5 15H9v4.5"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
      </button>
    </div>
  </div>
</template>

<style scoped>
.mc-video {
  position: relative;
  width: 100%;
  height: 100%;
  aspect-ratio: 16 / 9;
  border-radius: var(--mc-radius-lg);
  overflow: hidden;
  /* 视频流未就绪时的播放底：灯箱底档（不随主题反转） */
  background: var(--mc-overlay-deep, rgba(24, 24, 26, 0.94));
  color: var(--mc-video-fg);
  line-height: 0;
  outline: none;
  user-select: none;
}

.mc-video:focus-visible {
  box-shadow: 0 0 0 2px var(--td-brand-color);
}

.mc-video__media {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
}

/* ===== 封面（未加载） ===== */
.mc-video__cover {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  border: none;
  background: transparent;
  color: var(--mc-video-fg);
  cursor: pointer;
  padding: 0;
}

.mc-video__cover-play {
  display: grid;
  place-items: center;
  width: 54px;
  height: 54px;
  border-radius: 50%;
  background: var(--mc-video-veil-soft);
  border: 1px solid var(--mc-video-line);
  backdrop-filter: blur(8px);
  box-shadow: var(--mc-video-shadow-sm);
  transition:
    transform var(--mc-dur-base, 200ms) var(--mc-ease-spring, cubic-bezier(0.34, 1.56, 0.64, 1)),
    background var(--mc-dur-instant, 120ms) var(--mc-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

.mc-video__cover:hover .mc-video__cover-play {
  transform: scale(1.08);
  background: var(--mc-video-veil-strong);
}

.mc-video__cover-hint {
  font-size: var(--mc-fs-sm, 12px);
  line-height: 1.4;
  opacity: 0.82;
}

/* ===== 中央播放键（已加载但暂停） ===== */
.mc-video__center {
  position: absolute;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  display: grid;
  place-items: center;
  width: 56px;
  height: 56px;
  padding: 0;
  border-radius: 50%;
  border: 1px solid var(--mc-video-line-soft);
  background: var(--mc-video-backdrop);
  backdrop-filter: blur(6px);
  box-shadow: var(--mc-video-shadow);
  color: var(--mc-video-fg);
  cursor: pointer;
  transition:
    transform var(--mc-dur-base, 200ms) var(--mc-ease-spring, cubic-bezier(0.34, 1.56, 0.64, 1)),
    background var(--mc-dur-instant, 120ms) var(--mc-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

.mc-video__center:hover {
  transform: translate(-50%, -50%) scale(1.06);
  background: var(--mc-video-backdrop-strong);
}

/* ===== 缓冲 / 失败 ===== */
.mc-video__spinner {
  position: absolute;
  top: 50%;
  left: 50%;
  width: 34px;
  height: 34px;
  margin: -17px 0 0 -17px;
  border-radius: 50%;
  border: 2px solid var(--mc-video-ring);
  border-top-color: var(--mc-video-fg);
  animation: mc-video-spin 0.9s linear infinite;
}

@keyframes mc-video-spin {
  to {
    transform: rotate(360deg);
  }
}

.mc-video__error {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  font-size: var(--mc-fs-sm, 12px);
  line-height: 1.4;
}

.mc-video__retry {
  border: 1px solid var(--mc-video-line-strong);
  background: var(--mc-video-veil-faint);
  color: var(--mc-video-fg);
  border-radius: var(--mc-radius-pill, 999px);
  padding: 4px 16px;
  font-size: var(--mc-fs-sm, 12px);
  line-height: 1.6;
  cursor: pointer;
  transition: background var(--mc-dur-instant, 120ms) var(--mc-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

.mc-video__retry:hover {
  background: var(--mc-video-veil-mid);
}

/* ===== 控制条 ===== */
.mc-video__controls {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 22px 8px 6px;
  background: var(--mc-video-scrim);
  opacity: 1;
  transition: opacity var(--mc-dur-base, 200ms) var(--mc-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

.mc-video.is-controls-hidden .mc-video__controls {
  opacity: 0;
  pointer-events: none;
}

.mc-video__btn {
  flex-shrink: 0;
  width: 28px;
  height: 28px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: var(--mc-video-fg);
  cursor: pointer;
  transition: background var(--mc-dur-instant, 120ms) var(--mc-ease-out, cubic-bezier(0.22, 1, 0.36, 1));
}

.mc-video__btn:hover:not(:disabled) {
  background: var(--mc-video-veil);
}

.mc-video__volume {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
}

.mc-video__volume-range {
  width: 72px;
  height: 4px;
  margin: 0;
  appearance: none;
  border-radius: 999px;
  background: linear-gradient(
    to right,
    var(--mc-video-fg) var(--mc-video-volume, 100%),
    var(--mc-video-veil) var(--mc-video-volume, 100%)
  );
  cursor: pointer;
}

.mc-video__volume-range::-webkit-slider-thumb {
  appearance: none;
  width: 12px;
  height: 12px;
  border: 0;
  border-radius: 50%;
  background: var(--mc-video-fg);
}

.mc-video__volume-range::-moz-range-thumb {
  width: 12px;
  height: 12px;
  border: 0;
  border-radius: 50%;
  background: var(--mc-video-fg);
}

.mc-video__volume-range:focus-visible {
  outline: 2px solid var(--mc-video-fg);
  outline-offset: 2px;
}

.mc-video__volume-value {
  min-width: 20px;
  font-size: 12px;
  line-height: 1;
  text-align: right;
  color: var(--mc-video-fg);
  font-variant-numeric: tabular-nums;
}

.mc-video__btn:disabled {
  opacity: 0.45;
  cursor: default;
}

.mc-video__time {
  flex-shrink: 0;
  font-size: var(--mc-fs-caption, 11px);
  line-height: 1.4;
  opacity: 0.9;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

/* 进度条：命中区比视觉条高，方便拖拽 */
.mc-video__track {
  position: relative;
  flex: 1;
  min-width: 32px;
  height: 16px;
  display: flex;
  align-items: center;
  cursor: pointer;
  touch-action: none;
}

.mc-video__track-bg,
.mc-video__track-buffer,
.mc-video__track-play {
  position: absolute;
  left: 0;
  right: 0;
  top: 50%;
  height: 3px;
  margin-top: -1.5px;
  border-radius: 2px;
  transform-origin: left center;
}

.mc-video__track-bg {
  background: var(--mc-video-veil-track);
}

.mc-video__track-buffer {
  background: var(--mc-video-veil-buffer);
}

.mc-video__track-play {
  background: var(--td-brand-color);
}

/* ===== 全屏 ===== */
.mc-video:fullscreen {
  width: 100vw;
  height: 100vh;
  /* 手机上 100vh 是「地址栏隐藏后」的高度，全屏播放器会超出可视区；dvh 跟随当前视口 */
  height: 100dvh;
  aspect-ratio: auto;
  border-radius: 0;
  background: var(--mc-video-stage);
}

@media (prefers-reduced-motion: reduce) {
  .mc-video__spinner {
    animation: none;
  }

  .mc-video__cover-play,
  .mc-video__center {
    transition: none;
  }
}
</style>

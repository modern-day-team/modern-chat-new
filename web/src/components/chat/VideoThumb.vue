<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import { captureVideoPoster } from '@/composables/videoPoster'
import { MAX_POSTER_CACHE, loadPersistedPoster, persistPoster, posterCache } from '@/composables/videoPosterCache'
import { useVideoPreview } from '@/composables/videoPreview'

/**
 * 聊天里的视频缩略图：进视口后抓取首帧作为封面，点击打开弹层播放。
 * 不在列表里内嵌播放器，避免自动播放、多个视频同时出声与浏览器下载浮层。
 */
const props = withDefaults(
  defineProps<{
    src: string
    sourceUrl?: string
    autoLoadBytes?: number
  }>(),
  { sourceUrl: '', autoLoadBytes: undefined },
)

const { t } = useAppI18n()
const { openVideoPreview } = useVideoPreview()


const root = ref<HTMLButtonElement | null>(null)
const poster = ref('')
let observer: IntersectionObserver | null = null
let controller: AbortController | null = null
let visible = false
// 未进缓存的 objectURL 由本组件持有，替换/卸载时回收，避免缓存满后泄漏。
let ownedUrl = ''

function releaseOwned() {
  if (!ownedUrl) return
  URL.revokeObjectURL(ownedUrl)
  ownedUrl = ''
}

function adoptPoster(blob: Blob) {
  const url = URL.createObjectURL(blob)
  if (posterCache.size < MAX_POSTER_CACHE) {
    posterCache.set(props.src, url)
  } else {
    releaseOwned()
    ownedUrl = url
  }
  poster.value = url
}

function startCapture() {
  if (poster.value || controller) return
  const cached = posterCache.get(props.src)
  if (cached) {
    poster.value = cached
    return
  }
  const current = new AbortController()
  controller = current
  void (async () => {
    try {
      const persisted = await loadPersistedPoster(props.src)
      if (current.signal.aborted) return
      if (persisted) {
        adoptPoster(persisted)
        return
      }
      const blob = await captureVideoPoster(props.src, { signal: current.signal })
      if (current.signal.aborted) return
      adoptPoster(blob)
      void persistPoster(props.src, blob)
    } catch {
      /* 抓帧失败保持占位 */
    } finally {
      if (controller === current) controller = null
    }
  })()
}

function open() {
  openVideoPreview({
    src: props.src,
    sourceUrl: props.sourceUrl,
    autoLoadBytes: props.autoLoadBytes,
  })
}

onMounted(() => {
  const el = root.value
  if (!el || typeof IntersectionObserver === 'undefined') {
    visible = true
    startCapture()
    return
  }
  observer = new IntersectionObserver(
    (entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return
      observer?.disconnect()
      observer = null
      visible = true
      startCapture()
    },
    { rootMargin: '200px' },
  )
  observer.observe(el)
})

watch(
  () => props.src,
  () => {
    controller?.abort()
    controller = null
    releaseOwned()
    poster.value = posterCache.get(props.src) ?? ''
    if (visible) startCapture()
  },
)

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  controller?.abort()
  controller = null
  releaseOwned()
})
</script>

<template>
  <button type="button" ref="root" class="mc-vthumb" :aria-label="t('message.videoPlay')" @click="open">
    <img v-if="poster" class="mc-vthumb__poster" :src="poster" alt="" draggable="false" decoding="async" />
    <span class="mc-vthumb__play" aria-hidden="true">
      <svg width="22" height="22" viewBox="0 0 24 24" fill="currentColor">
        <path d="M8 5.5v13l11-6.5z" />
      </svg>
    </span>
  </button>
</template>

<style scoped>
.mc-vthumb {
  position: relative;
  display: block;
  width: 100%;
  height: 100%;
  padding: 0;
  border: 0;
  background: var(--mc-video-stage);
  color: var(--mc-video-fg);
  cursor: pointer;
  line-height: 0;
}

.mc-vthumb:focus-visible {
  outline: 2px solid var(--mc-video-fg);
  outline-offset: -2px;
}

.mc-vthumb__poster {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  pointer-events: none;
}

.mc-vthumb__play {
  position: absolute;
  left: 50%;
  top: 50%;
  display: grid;
  place-items: center;
  width: 46px;
  height: 46px;
  border-radius: 50%;
  background: var(--mc-video-backdrop-strong);
  box-shadow: var(--mc-video-shadow-sm);
  transform: translate(-50%, -50%);
  transition: transform 0.16s ease, background 0.16s ease;
}

.mc-vthumb:hover .mc-vthumb__play,
.mc-vthumb:focus-visible .mc-vthumb__play {
  background: var(--mc-video-veil-strong);
  transform: translate(-50%, -50%) scale(1.06);
}

@media (prefers-reduced-motion: reduce) {
  .mc-vthumb__play {
    transition: none;
  }

  .mc-vthumb:hover .mc-vthumb__play,
  .mc-vthumb:focus-visible .mc-vthumb__play {
    transform: translate(-50%, -50%);
  }
}
</style>

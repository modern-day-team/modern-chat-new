<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import { captureVideoPoster } from '@/composables/videoPoster'
import { useVideoPreview } from '@/composables/videoPreview'
import { exceedsAutoLoadLimit } from '@/config/videoPreference'
import { usePrefsStore } from '@/stores/prefs'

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
const prefs = usePrefsStore()

const posterCache = new Map<string, string>()
const MAX_POSTER_CACHE = 60

const root = ref<HTMLButtonElement | null>(null)
const poster = ref('')
let controller: AbortController | null = null
let observer: IntersectionObserver | null = null

function allowPoster() {
  if (!prefs.videoAutoLoad.enabled) return false
  return props.autoLoadBytes == null || !exceedsAutoLoadLimit(prefs.videoAutoLoad, props.autoLoadBytes)
}

function startCapture() {
  if (poster.value || controller) return
  if (!allowPoster()) return
  const cached = posterCache.get(props.src)
  if (cached) {
    poster.value = cached
    return
  }
  controller = new AbortController()
  const current = controller
  captureVideoPoster(props.src, { signal: current.signal })
    .then((blob) => {
      if (current.signal.aborted) return
      const url = URL.createObjectURL(blob)
      poster.value = url
      if (posterCache.size < MAX_POSTER_CACHE) posterCache.set(props.src, url)
    })
    .catch(() => {})
    .finally(() => {
      if (controller === current) controller = null
    })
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
    startCapture()
    return
  }
  observer = new IntersectionObserver(
    (entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return
      observer?.disconnect()
      observer = null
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
    poster.value = posterCache.get(props.src) ?? ''
  },
)

watch(() => [prefs.videoAutoLoad.enabled, prefs.videoAutoLoad.maxMB], () => startCapture())

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  controller?.abort()
  controller = null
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
  background: linear-gradient(160deg, var(--mc-video-veil-strong), var(--mc-video-veil-soft));
  color: var(--mc-video-fg);
  cursor: pointer;
  line-height: 0;
}

.mc-vthumb:focus-visible {
  outline: 2px solid var(--mc-brand-primary, #3b82f6);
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
  background: var(--mc-video-veil-strong);
  box-shadow: 0 2px 10px rgba(0, 0, 0, 0.35);
  transform: translate(-50%, -50%);
  transition: transform 0.16s ease, background 0.16s ease;
}

.mc-vthumb:hover .mc-vthumb__play,
.mc-vthumb:focus-visible .mc-vthumb__play {
  background: var(--mc-video-accent, #3b82f6);
  transform: translate(-50%, -50%) scale(1.06);
}
</style>

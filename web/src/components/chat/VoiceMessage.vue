<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'

/**
 * 语音消息气泡。
 *
 * 用自定义播放器而不是原生 <audio controls>：
 *   - 原生控件高度 34px 且样式不可控，和消息气泡的观感完全不搭；
 *   - 气泡宽度随时长变化（微信那种），需要读到 duration；
 *   - 同时只允许一条语音在播。
 *
 * 性能优化：
 *   - preload="none"：历史语音不预加载元数据，点击播放才发请求（减少请求）；
 *   - 时长按 src 缓存到 localStorage：首次加载后气泡宽度不再从 96px 跳变（稳定渲染）。
 */

const props = withDefaults(defineProps<{ src: string; mine?: boolean }>(), { mine: false })

const audioEl = ref<HTMLAudioElement | null>(null)
const playing = ref(false)
/** 实际播放源：点击前为空，避免浏览器 prefetch；点击后才赋值。 */
const audioSrc = ref('')
const duration = ref(0)
const current = ref(0)
const failed = ref(false)

/** 按 URL 缓存时长：同一条语音重进会话不再跳宽 */
function cachedDuration(): number {
  try {
    const raw = localStorage.getItem('mc_voice_duration')
    if (!raw) return 0
    const map = JSON.parse(raw) as Record<string, number>
    const cached = map[props.src]
    return cached !== undefined && Number.isFinite(cached) ? cached : 0
  } catch {
    return 0
  }
}
function rememberDuration(sec: number) {
  if (!Number.isFinite(sec) || sec <= 0) return
  try {
    const raw = localStorage.getItem('mc_voice_duration')
    const map = raw ? (JSON.parse(raw) as Record<string, number>) : {}
    map[props.src] = sec
    // 只保留最近 200 条，避免 localStorage 无限增长
    const keys = Object.keys(map)
    if (keys.length > 200 && keys[0]) delete map[keys[0]]
    localStorage.setItem('mc_voice_duration', JSON.stringify(map))
  } catch {
    /* 隐私模式忽略 */
  }
}
duration.value = cachedDuration()

/** 气泡宽度随时长增长：1s → 96px，60s 封顶 220px */
const bubbleWidth = computed(() => {
  if (!duration.value) return 96
  const ratio = Math.min(1, duration.value / 30)
  return Math.round(96 + ratio * 124)
})

const label = computed(() => {
  const d = playing.value ? current.value : duration.value
  const s = Math.max(0, Math.round(d))
  const m = Math.floor(s / 60)
  const sec = String(s % 60).padStart(2, '0')
  return duration.value ? `${m}:${sec}` : '--:--'
})

/** 全局同一时刻只播一条 */
const CURRENT_KEY = 'mc-playing-voice'

function onMeta() {
  const el = audioEl.value
  if (!el) return
  // 录制生成的 webm 有时 duration 是 Infinity，seek 到极大值后能逼出真实值
  if (!Number.isFinite(el.duration)) {
    el.currentTime = 1e101
    const fix = () => {
      el.removeEventListener('timeupdate', fix)
      if (Number.isFinite(el.duration)) {
        duration.value = el.duration
        el.currentTime = 0
      }
    }
    el.addEventListener('timeupdate', fix)
    return
  }
  duration.value = el.duration
  rememberDuration(el.duration)
  current.value = 0
}

function isCurrent(id: string) {
  return (window as unknown as Record<string, string>)[CURRENT_KEY] === id
}

const myId = Math.random().toString(36).slice(2)

/** 抢占播放权：其它语音在 timeupdate 里发现不是自己就会暂停 */
function claimPlayback() {
  ;(window as unknown as Record<string, string>)[CURRENT_KEY] = myId
}

function toggle() {
    // 每次点击都重置失败态：上一次可能只是加载被中断，不应永久锁死
    failed.value = false
  const el = audioEl.value
  if (!el || failed.value) return
  if (playing.value) {
    el.pause()
    playing.value = false
    return
  }
  // 按需加载：首次点击才绑定 src，浏览器此时才发请求
  if (!audioSrc.value) audioSrc.value = props.src
      // 直接命令式写入 src 并 load：Vue 的属性更新在下一个微任务，play() 若在此前执行会因无源而失败
      if (el.getAttribute('src') !== props.src) {
        el.src = props.src
        el.load()
      }
  // 停掉正在播的语音（含合并转发里的原生 audio）
  document.querySelectorAll('audio').forEach((a) => {
    if (a !== el) (a as HTMLAudioElement).pause()
  })
  claimPlayback()
  // src 刚赋值时 readyState 可能还是 HAVE_NOTHING，play() 会等待加载而非立即失败
  void el.play().catch(() => {
    failed.value = true
  })
}

function onTime() {
  const el = audioEl.value
  if (!el) return
  current.value = el.currentTime
  if (!isCurrent(myId)) {
    el.pause()
    playing.value = false
  }
}

function onEnd() {
  playing.value = false
  current.value = 0
  if (audioEl.value) audioEl.value.currentTime = 0
}

function onPlay() {
  playing.value = true
}
function onPause() {
  playing.value = false
}

onBeforeUnmount(() => {
  audioEl.value?.pause()
  if (isCurrent(myId)) {
    delete (window as unknown as Record<string, string>)[CURRENT_KEY]
  }
})
</script>

<template>
  <div class="mc-voice" :class="{ 'is-mine': mine, 'is-failed': failed }" :style="{ width: `${bubbleWidth}px` }">
    <button
      type="button"
      class="mc-voice__btn"
      :aria-label="playing ? '暂停' : '播放'"
      @click="toggle"
    >
      <!-- 播放 / 暂停 -->
      <svg v-if="!playing" width="14" height="14" viewBox="0 0 24 24" aria-hidden="true">
        <path d="M8 5.5v13l11-6.5z" fill="currentColor" />
      </svg>
      <svg v-else width="14" height="14" viewBox="0 0 24 24" aria-hidden="true">
        <rect x="7" y="5.5" width="3.6" height="13" rx="1.2" fill="currentColor" />
        <rect x="13.4" y="5.5" width="3.6" height="13" rx="1.2" fill="currentColor" />
      </svg>
    </button>

    <!-- 进度条：用 scaleX 而不是 width，避免每帧触发布局 -->
    <span class="mc-voice__track" aria-hidden="true">
      <i class="mc-voice__bar" :style="{ transform: `scaleX(${duration ? current / duration : 0})` }" />
    </span>

    <span class="mc-voice__time num">{{ failed ? '无法播放' : label }}</span>

    <audio
      ref="audioEl"
      data-voice
      :src="props.src"
      preload="none"
      @loadedmetadata="onMeta"
      @timeupdate="onTime"
      @play="onPlay"
      @pause="onPause"
      @ended="onEnd"
      @error="failed = true"
    />
  </div>
</template>

<style scoped>
.mc-voice {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 12px;
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  transition: width var(--mc-dur-base) var(--mc-ease-out);
}

.mc-voice.is-mine {
  background: var(--td-brand-color);
  color: var(--td-text-color-anti);
}

.mc-voice.is-failed {
  opacity: 0.6;
}

.mc-voice__btn {
  flex-shrink: 0;
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: inherit;
  cursor: pointer;
  padding: 0;
}

.mc-voice__btn:hover {
  background: color-mix(in srgb, currentcolor 16%, transparent);
}

.mc-voice__track {
  position: relative;
  flex: 1;
  min-width: 28px;
  height: 3px;
  border-radius: 2px;
  background: color-mix(in srgb, currentcolor 26%, transparent);
  overflow: hidden;
}

.mc-voice__bar {
  position: absolute;
  inset: 0;
  transform-origin: left center;
  border-radius: 2px;
  background: currentcolor;
  will-change: transform;
}

.mc-voice__time {
  flex-shrink: 0;
  font-size: var(--mc-fs-caption);
  opacity: 0.85;
}

/* 原生 audio 只用来解码，不显示 */
audio {
  display: none;
}
</style>

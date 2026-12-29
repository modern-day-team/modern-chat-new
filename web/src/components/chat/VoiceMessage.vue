<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { WAVEFORM_BARS, loadWaveform, peakHeightPercent, readCachedWaveform } from './voiceWaveform'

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
 *   - 时长按 src 缓存到 localStorage：首次加载后气泡宽度不再从 96px 跳变（稳定渲染）；
 *   - 波形（24 根峰值柱）同样按需加载 + 缓存：未点击前只画等高占位柱，
 *     首次播放/拖动才 fetch → 解码 → 缓存，历史消息零额外媒体请求。
 */

const props = withDefaults(defineProps<{ src: string; mine?: boolean }>(), { mine: false })

const audioEl = ref<HTMLAudioElement | null>(null)
const waveEl = ref<HTMLElement | null>(null)
const playing = ref(false)
/** 实际播放源：点击前为空，避免浏览器 prefetch；点击后才赋值。 */
const audioSrc = ref('')
const duration = ref(0)
const current = ref(0)
const failed = ref(false)

/** 波形峰值（0–100）：null 表示还没解码，渲染等高占位柱 */
const peaks = ref<number[] | null>(null)
let waveformLoading = false

/** 占位柱高度：未解码波形时所有柱子等高，保持气泡宽度稳定 */
const PLACEHOLDER_HEIGHT = 32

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
peaks.value = readCachedWaveform(props.src)

/** 源变化（极少见，列表复用节点）时重置波形与时长 */
watch(
  () => props.src,
  (next) => {
    peaks.value = readCachedWaveform(next)
    waveformLoading = false
    duration.value = cachedDuration()
    current.value = 0
  },
)

/** 气泡宽度随时长增长：1s → 96px，60s 封顶 220px（波形占满剩余空间） */
const bubbleWidth = computed(() => {
  if (!duration.value) return 148
  const ratio = Math.min(1, duration.value / 30)
  return Math.round(148 + ratio * 88)
})

/** 柱子高度百分比：24 根固定，未解码时全部等高占位 */
const barHeights = computed<number[]>(() => {
  if (!peaks.value) return Array.from({ length: WAVEFORM_BARS }, (): number => PLACEHOLDER_HEIGHT)
  return peaks.value.map((v) => peakHeightPercent(v))
})

/** 已播放进度 0–1：用于把已播过的柱子点亮 */
const progress = computed(() => {
  if (!duration.value) return 0
  return Math.min(1, Math.max(0, current.value / duration.value))
})

const litBars = computed(() => Math.round(progress.value * barHeights.value.length))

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

/** 按需加载波形：命中缓存直接出图，失败保持占位柱（不影响播放与拖动） */
async function ensureWaveform() {
  if (peaks.value || waveformLoading) return
  waveformLoading = true
  try {
    peaks.value = await loadWaveform(props.src, props.src)
  } catch {
    /* 波形只是视觉增益，解码失败静默降级 */
  } finally {
    waveformLoading = false
  }
}

/** 可用的音频时长：优先取真实媒体时长，其次取缓存的时长 */
function effectiveDuration(): number {
  const el = audioEl.value
  if (el && Number.isFinite(el.duration) && el.duration > 0) return el.duration
  return duration.value
}

/** 跳转到指定秒数（自动夹在 [0, duration] 内） */
function seekTo(sec: number) {
  const el = audioEl.value
  if (!el) return
  const dur = effectiveDuration()
  const target = dur > 0 ? Math.min(dur, Math.max(0, sec)) : Math.max(0, sec)
  el.currentTime = target
  current.value = target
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
  void ensureWaveform()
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

/* ----------------------------- 波形区拖动 seek ----------------------------- */

/** 拖动中：松手前不恢复播放 */
let dragging = false
/** 按下时是否在播：松手按原播放态续播 */
let resumeAfterDrag = false

/** 指针位置 → 比例 0–1；拿不到布局信息时返回 null（例如纯键盘操作） */
function ratioFromClientX(clientX: number): number | null {
  const el = waveEl.value
  if (!el) return null
  const rect = el.getBoundingClientRect()
  if (!rect.width) return null
  return Math.min(1, Math.max(0, (clientX - rect.left) / rect.width))
}

function seekByClientX(clientX: number) {
  const dur = effectiveDuration()
  const ratio = ratioFromClientX(clientX)
  if (ratio === null || dur <= 0) return
  seekTo(ratio * dur)
}

function onPointerDown(e: PointerEvent) {
  if (effectiveDuration() <= 0) return
  const el = audioEl.value
  if (!el) return
  e.preventDefault()
  dragging = true
  resumeAfterDrag = playing.value
  // 拖动时暂停：不然松手前音频还在往前跑，指针与进度对不上
  if (resumeAfterDrag) {
    el.pause()
    playing.value = false
  }
  // 波形同样按需加载：没播过就直接拖也能出图
  void ensureWaveform()
  // 拖出气泡也能继续跟随，所以监听挂在 window 上
  window.addEventListener('pointermove', onPointerMove)
  window.addEventListener('pointerup', onPointerUp)
  window.addEventListener('pointercancel', onPointerUp)
  try {
    waveEl.value?.setPointerCapture?.(e.pointerId)
  } catch {
    /* 某些环境不支持指针捕获，忽略 */
  }
  seekByClientX(e.clientX)
}

function onPointerMove(e: PointerEvent) {
  if (!dragging) return
  e.preventDefault()
  seekByClientX(e.clientX)
}

function onPointerUp(e: PointerEvent) {
  if (!dragging) return
  seekByClientX(e.clientX)
  // 先取出续播标志，stopDrag 会把它清掉
  const shouldResume = resumeAfterDrag
  stopDrag()
  // 原本在播就续播（被打断的播放不留在暂停态）
  if (shouldResume) {
    const el = audioEl.value
    if (el) {
      claimPlayback()
      void el.play().catch(() => {
        failed.value = true
      })
    }
  }
}

function stopDrag() {
  dragging = false
  resumeAfterDrag = false
  window.removeEventListener('pointermove', onPointerMove)
  window.removeEventListener('pointerup', onPointerUp)
  window.removeEventListener('pointercancel', onPointerUp)
}

/** 键盘：←/→ ±1s，Home/End 首尾 */
function onWaveKeydown(e: KeyboardEvent) {
  const el = audioEl.value
  if (!el) return
  const dur = effectiveDuration()
  if (dur <= 0) return
  let target: number | null = null
  if (e.key === 'ArrowRight' || e.key === 'ArrowUp') target = el.currentTime + 1
  else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') target = el.currentTime - 1
  else if (e.key === 'Home') target = 0
  else if (e.key === 'End') target = dur
  if (target === null) return
  e.preventDefault()
  seekTo(target)
}

onBeforeUnmount(() => {
  stopDrag()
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

    <!-- 波形：24 根峰值柱 + 已播点亮；同时是可拖动 / 可键盘操作的进度条 -->
    <span
      ref="waveEl"
      class="mc-voice__wave"
      role="slider"
      tabindex="0"
      aria-label="播放进度"
      aria-valuemin="0"
      :aria-valuemax="Math.round(effectiveDuration())"
      :aria-valuenow="Math.round(current)"
      :aria-valuetext="label"
      @pointerdown="onPointerDown"
      @keydown="onWaveKeydown"
    >
      <i
        v-for="(h, i) in barHeights"
        :key="i"
        class="mc-voice__bar"
        :class="{ 'is-lit': i < litBars }"
        :style="{ height: `${h}%` }"
        aria-hidden="true"
      />
    </span>

    <span class="mc-voice__time num">{{ failed ? '无法播放' : label }}</span>

    <audio
      ref="audioEl"
      data-voice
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

/* 波形区：固定 28px 高，柱子按百分比伸缩；触屏拖动禁止滚动抢手势 */
.mc-voice__wave {
  flex: 1;
  min-width: 72px;
  height: 28px;
  display: flex;
  align-items: center;
  gap: 2px;
  cursor: pointer;
  outline: none;
  touch-action: none;
  -webkit-tap-highlight-color: transparent;
}

.mc-voice__wave:focus-visible {
  outline: 2px solid currentcolor;
  outline-offset: 2px;
  border-radius: var(--mc-radius-sm);
}

.mc-voice__bar {
  flex: 1;
  min-width: 1px;
  max-height: 100%;
  border-radius: 1px;
  background: currentcolor;
  opacity: 0.42;
  transition: opacity var(--mc-dur-fast) linear;
}

.mc-voice__bar.is-lit {
  opacity: 1;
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

@media (prefers-reduced-motion: reduce) {
  .mc-voice,
  .mc-voice__bar {
    transition: none;
  }
}
</style>

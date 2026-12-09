<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import {
  MIN_SCALE,
  SCALE_EPSILON,
  clampPan as clampPanTo,
  clampScale,
  oneToOneScale,
  panLimit,
  zoomTranslation,
} from './lightboxMath'

/**
 * 图片灯箱：滚轮 / 双指缩放、拖动平移、双击在「适应窗口 / 1:1」间切换。
 *
 * 为什么不用现成库：只需要一层 transform 与指针事件，引一个 20KB 的库
 * 换不来什么；项目也不允许随意加依赖。
 *
 * 性能与手感：
 *   - 只动 transform（translate3d + scale），走合成层，不触发布局；
 *   - 缩放以光标为中心：记下光标处的「内容坐标」，缩放后重新算位移把它钉住；
 *   - 拖动时关掉过渡，否则每次 pointermove 都有一段补间，跟手会很松。
 *
 * 缩放的数学计算抽在 lightboxMath.ts 里（纯函数，有单测）。
 */
const props = defineProps<{ src: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useAppI18n()

/** 灯箱内边距：与 .mc-lb 的 padding 保持一致，用于算平移边界 */
const PAD = 32

const rootEl = ref<HTMLDivElement | null>(null)
const imgEl = ref<HTMLImageElement | null>(null)

const scale = ref(1)
const tx = ref(0)
const ty = ref(0)

/** 拖动中 / 捏合中：都关掉 transition，跟手优先 */
const dragging = ref(false)
const gesturing = ref(false)
/** 双击切换时给一次补间：只有离散的「跳一档」才值得动画 */
const animating = ref(false)

/** 指针按下后是否真的移动了：移动过就不再当点击（否则拖完松手会关灯箱） */
let moved = false
/** 按下时是否落在背景上（点图本身不该关闭） */
let pressedOnBackground = false
/** 已做指针捕获的 pointerId：只在真的开始拖动 / 捏合后才捕获，避免吞掉点击 */
const captured = new Set<number>()
let animTimer: ReturnType<typeof setTimeout> | undefined

const transformStyle = computed(() => ({
  transform: `translate3d(${tx.value}px, ${ty.value}px, 0) scale(${scale.value})`,
}))

const zoomLabel = computed(() => `${Math.round(scale.value * 100)}%`)

/** 图片在 1x（适应窗口）时的显示尺寸：transform 不改布局盒，clientWidth 始终是这个基准 */
function baseSize(): { w: number; h: number } {
  const img = imgEl.value
  return { w: img?.clientWidth ?? 0, h: img?.clientHeight ?? 0 }
}

/** 视口可用区域（去掉内边距） */
function viewportSize(): { w: number; h: number } {
  return { w: window.innerWidth - PAD * 2, h: window.innerHeight - PAD * 2 }
}

/** 把位移限制在「图片放大后多出来的那部分」内，放大时不会把图拖出屏幕外 */
function clampPan() {
  const { w, h } = baseSize()
  if (w <= 0 || h <= 0) {
    tx.value = 0
    ty.value = 0
    return
  }
  const limit = panLimit({ w, h }, viewportSize(), scale.value)
  const next = clampPanTo({ tx: tx.value, ty: ty.value }, limit)
  tx.value = next.tx
  ty.value = next.ty
}

/** 以视口坐标 (clientX, clientY) 为锚点缩放到 nextScale */
function zoomAt(nextScale: number, clientX: number, clientY: number) {
  const s = clampScale(nextScale)
  if (s === scale.value) {
    clampPan()
    return
  }
  const anchor = {
    dx: clientX - window.innerWidth / 2,
    dy: clientY - window.innerHeight / 2,
  }
  const next = zoomTranslation({ tx: tx.value, ty: ty.value }, anchor, s / scale.value)
  tx.value = next.tx
  ty.value = next.ty
  scale.value = s
  clampPan()
}

function resetView() {
  scale.value = 1
  tx.value = 0
  ty.value = 0
}

/**
 * 先挂上 is-animating 再改 transform（跨一帧），否则 transition 与 transform
 * 在同一次样式计算里落地，CSS 不会产生补间。
 */
function animate(change: () => void) {
  animating.value = true
  requestAnimationFrame(() => {
    change()
    clearTimeout(animTimer)
    animTimer = setTimeout(() => {
      animating.value = false
    }, 260)
  })
}

function onWheel(e: WheelEvent) {
  e.preventDefault()
  // deltaMode: 0=像素 1=行 2=页；行/页模式需要换算，否则一次滚轮跳一大截
  const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? 100 : 1
  const factor = Math.exp(-e.deltaY * unit * 0.0015)
  zoomAt(scale.value * factor, e.clientX, e.clientY)
}

/**
 * 双击：适应窗口 ↔ 1:1。
 * 1:1 = 一个 CSS 像素对应一个图片像素，scale 取 naturalWidth / 当前显示宽度
 * （适应窗口按比例缩放，宽高算出来的倍率一致）。
 */
function onDblClick(e: MouseEvent) {
  if (scale.value > MIN_SCALE + SCALE_EPSILON) {
    animate(() => resetView())
    return
  }
  const img = imgEl.value
  if (!img) return
  const { w } = baseSize()
  if (w <= 0) return
  const oneToOne = oneToOneScale(img.naturalWidth, w)
  if (oneToOne <= MIN_SCALE + SCALE_EPSILON) return
  animate(() => zoomAt(oneToOne, e.clientX, e.clientY))
}

// ===== 拖动 / 捏合 =====

const pointers = new Map<number, { x: number; y: number }>()
let dragStart = { x: 0, y: 0, tx: 0, ty: 0 }
let pinchStartDist = 0
let pinchStartScale = 1

/**
 * 只在「确实开始拖动 / 捏合」时才做指针捕获。
 * 一按下就捕获会把 pointerup 一起重定向到根节点，click 的目标随之变成根节点，
 * 图片上的单击就会被误判成「点了背景」而关闭灯箱。
 */
function capture(e: PointerEvent) {
  if (captured.has(e.pointerId)) return
  const el = rootEl.value
  if (!el) return
  el.setPointerCapture?.(e.pointerId)
  captured.add(e.pointerId)
}

function release(e: PointerEvent) {
  if (!captured.has(e.pointerId)) return
  rootEl.value?.releasePointerCapture?.(e.pointerId)
  captured.delete(e.pointerId)
}

function onPointerDown(e: PointerEvent) {
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })
  moved = false
  pressedOnBackground = e.target === rootEl.value

  if (pointers.size >= 2) {
    // 第二根手指落下：切到捏合，停止单指平移
    dragging.value = false
    gesturing.value = true
    capture(e)
    const [a, b] = [...pointers.values()]
    if (!a || !b) return
    pinchStartDist = Math.hypot(a.x - b.x, a.y - b.y) || 1
    pinchStartScale = scale.value
    return
  }

  dragStart = { x: e.clientX, y: e.clientY, tx: tx.value, ty: ty.value }
  // 1x 时图没溢出视口，拖动没有意义（也避免误触）
  dragging.value = scale.value > MIN_SCALE
}

function onPointerMove(e: PointerEvent) {
  if (!pointers.has(e.pointerId)) return
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })

  if (pointers.size >= 2) {
    capture(e)
    const [a, b] = [...pointers.values()]
    if (!a || !b) return
    const dist = Math.hypot(a.x - b.x, a.y - b.y) || 1
    zoomAt(pinchStartScale * (dist / pinchStartDist), (a.x + b.x) / 2, (a.y + b.y) / 2)
    moved = true
    return
  }

  if (!dragging.value) return
  const dx = e.clientX - dragStart.x
  const dy = e.clientY - dragStart.y
  if (Math.abs(dx) + Math.abs(dy) > 3) {
    moved = true
    capture(e)
  }
  if (!moved) return
  tx.value = dragStart.tx + dx
  ty.value = dragStart.ty + dy
  clampPan()
}

function endPointer(e: PointerEvent) {
  pointers.delete(e.pointerId)
  release(e)
  if (pointers.size < 2) gesturing.value = false
  if (pointers.size === 1) {
    // 捏合松开一根手指：用剩下那根重新起一次平移，避免位移突跳
    const [rest] = [...pointers.values()]
    if (rest) dragStart = { x: rest.x, y: rest.y, tx: tx.value, ty: ty.value }
    dragging.value = scale.value > MIN_SCALE
    return
  }
  if (pointers.size === 0) dragging.value = false
}

/** 点击背景关闭（点了图本身、或拖动 / 捏合过都不算） */
function onClick() {
  const wasMoved = moved
  moved = false
  if (wasMoved || !pressedOnBackground) return
  emit('close')
}

onMounted(() => {
  rootEl.value?.addEventListener('wheel', onWheel, { passive: false })
  rootEl.value?.focus({ preventScroll: true })
})

onBeforeUnmount(() => {
  rootEl.value?.removeEventListener('wheel', onWheel)
  clearTimeout(animTimer)
})
</script>

<template>
  <div
    ref="rootEl"
    class="mc-lb"
    :class="{ 'is-zoomed': scale > MIN_SCALE, 'is-dragging': dragging, 'is-gesturing': gesturing, 'is-animating': animating }"
    role="dialog"
    aria-modal="true"
    :aria-label="t('message.openImage')"
    tabindex="-1"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="endPointer"
    @pointercancel="endPointer"
    @click="onClick"
  >
    <img
      ref="imgEl"
      :src="props.src"
      alt=""
      draggable="false"
      decoding="async"
      :style="transformStyle"
      @dblclick.stop="onDblClick"
      @dragstart.prevent
    />

    <button
      type="button"
      class="mc-lb__close"
      :aria-label="t('common.close')"
      @click.stop="emit('close')"
    >
      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path d="M6 6l12 12M18 6L6 18" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
      </svg>
    </button>

    <span class="mc-lb__badge num">{{ zoomLabel }}</span>
    <span class="mc-lb__hint">{{ t('message.imageZoomHint') }}</span>
  </div>
</template>

<style scoped>
.mc-lb {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 32px;
  /* 灯箱底：全屏看图用的深色遮罩（亮暗共用，不随主题反转） */
  background: var(--mc-overlay-deep);
  overflow: hidden;
  /* 拖动 / 缩放时不要选中文字或图片 */
  user-select: none;
  -webkit-user-select: none;
  -webkit-tap-highlight-color: transparent;
  /* 触摸设备上必须关掉浏览器的默认手势（与播放器进度条轨道同理）：
     否则双指捏合会被当成页面缩放，浏览器直接发 pointercancel，灯箱捏合永远不生效 */
  touch-action: none;
  outline: none;
}

.mc-lb img {
  max-width: 100%;
  max-height: 100%;
  border-radius: var(--mc-radius-lg);
  box-shadow: var(--mc-elev-3);
  /* 只动 transform：合成层内平移+缩放，不重排。
     补间只在「双击跳档」时打开（.is-animating），滚轮 / 拖动必须即时跟手。 */
  transform-origin: center center;
  will-change: transform;
  cursor: zoom-in;
}

.mc-lb.is-animating img {
  transition: transform var(--mc-dur-base) var(--mc-ease-out);
}

/* 放大后可以拖：给抓取手势，拖动中换成抓取态 */
.mc-lb.is-zoomed img {
  cursor: grab;
}

.mc-lb.is-dragging img,
.mc-lb.is-gesturing img {
  cursor: grabbing;
}

.mc-lb__close {
  position: absolute;
  top: 16px;
  right: 16px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: none;
  border-radius: var(--mc-radius-pill);
  background: var(--mc-overlay);
  color: var(--td-text-color-anti);
  cursor: pointer;
  transition: background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-lb__close:hover {
  background: var(--mc-overlay-strong);
}

.mc-lb__badge {
  position: absolute;
  right: 16px;
  bottom: 16px;
  padding: 2px 9px;
  border-radius: var(--mc-radius-pill);
  background: var(--mc-overlay);
  color: var(--td-text-color-anti);
  font-size: var(--mc-fs-caption);
}

.mc-lb__hint {
  position: absolute;
  left: 50%;
  bottom: 16px;
  transform: translateX(-50%);
  padding: 2px 10px;
  border-radius: var(--mc-radius-pill);
  background: var(--mc-overlay);
  color: var(--td-text-color-anti);
  font-size: var(--mc-fs-caption);
  white-space: nowrap;
  pointer-events: none;
}

/* 手机上没有滚轮 / 双击，提示文案改为不显示，只留比例角标 */
@media (max-width: 640px) {
  .mc-lb__hint {
    display: none;
  }
}

/* 入场 / 出场（Transition name="mc-lb"）：只淡入淡出，不位移，避免和缩放变换打架 */
.mc-lb-enter-active,
.mc-lb-leave-active {
  transition: opacity var(--mc-dur-base) var(--mc-ease-out);
}

.mc-lb-enter-from,
.mc-lb-leave-to {
  opacity: 0;
}

@media (prefers-reduced-motion: reduce) {
  .mc-lb.is-animating img,
  .mc-lb-enter-active,
  .mc-lb-leave-active,
  .mc-lb__close {
    transition: none;
  }
}
</style>
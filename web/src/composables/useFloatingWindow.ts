import { onBeforeUnmount, ref, watch, type Ref } from 'vue'

/**
 * 通话浮窗的「可拖动 + 可调整大小」状态机（页面内浮层模式使用）。
 *
 * - 通过标题栏（拖动条）拖动；四个角均可拖拽调整大小；
 * - 最小尺寸按媒体类型不同：语音 340x150，视频 350x280；
 * - 位置与尺寸始终限制在视口内（四个角都不允许拖出页面）；
 * - 位置/尺寸变化会通过回调持久化（按媒体类型），下次通话沿用。
 */
export type FloatingMinSize = { w: number; h: number }
export type FloatingRect = { x: number; y: number; w: number; h: number }

const MIN_MARGIN = 4

function clampRect(r: FloatingRect, min: FloatingMinSize): FloatingRect {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800
  const w = Math.min(Math.max(r.w, min.w), Math.max(min.w, vw - MIN_MARGIN * 2))
  const h = Math.min(Math.max(r.h, min.h), Math.max(min.h, vh - MIN_MARGIN * 2))
  const x = Math.min(Math.max(r.x, MIN_MARGIN), Math.max(MIN_MARGIN, vw - w - MIN_MARGIN))
  const y = Math.min(Math.max(r.y, MIN_MARGIN), Math.max(MIN_MARGIN, vh - h - MIN_MARGIN))
  return { x, y, w, h }
}

/** 从右下角为基准的默认位置：右下 24px 处。 */
export function defaultRect(min: FloatingMinSize, w?: number, h?: number): FloatingRect {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800
  const rw = w ?? Math.max(min.w, 360)
  const rh = h ?? Math.max(min.h, min.w === 350 ? 380 : 200)
  return clampRect({ x: vw - rw - 24, y: vh - rh - 24, w: rw, h: rh }, min)
}

/**
 * 创建浮窗几何状态。
 * @param min 最小尺寸（随媒体类型变化）
 * @param persisted 已保存的几何（可选，首次挂载时使用）
 * @param onPersist 几何变化时回调（用于持久化）
 */
export function useFloatingWindow(
  min: Ref<FloatingMinSize>,
  persisted: Ref<FloatingRect | null>,
  onPersist: (r: FloatingRect) => void,
) {
  const rect = ref<FloatingRect>(defaultRect(min.value))

  // 拖动/缩放的 pointermove 频率可达 120Hz：用 rAF 合帧提交响应式 rect，
  // 每帧最多触发一次浮层重渲染；松手时同步 flush 保证持久化的是最终坐标。
  let rafId: number | undefined
  let pendingRect: FloatingRect | null = null

  function cancelPendingFrame() {
    if (rafId !== undefined && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafId)
    }
    rafId = undefined
    pendingRect = null
  }

  function flushRect() {
    if (rafId !== undefined && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafId)
    }
    rafId = undefined
    if (pendingRect) {
      rect.value = pendingRect
      pendingRect = null
    }
  }

  function queueRect(next: FloatingRect) {
    pendingRect = next
    if (typeof requestAnimationFrame !== 'function') {
      flushRect()
      return
    }
    if (rafId === undefined) {
      rafId = requestAnimationFrame(() => {
        rafId = undefined
        flushRect()
      })
    }
  }

  watch(
    () => min.value.w + 'x' + min.value.h,
    () => {
      cancelPendingFrame()
      rect.value = clampRect(rect.value, min.value)
    },
  )

  /** 初始化：使用已保存几何（或默认右下角），并夹在视口内。 */
  function init() {
    cancelPendingFrame()
    rect.value = persisted.value ? clampRect(persisted.value, min.value) : defaultRect(min.value)
  }

  function onViewportResize() {
    cancelPendingFrame()
    rect.value = clampRect(rect.value, min.value)
  }

  // ===== 拖动 =====
  let drag: { startX: number; startY: number; orig: FloatingRect } | null = null
  function startDrag(e: PointerEvent) {
    if (e.button !== undefined && e.button !== 0) return
    e.preventDefault()
    flushRect()
    drag = { startX: e.clientX, startY: e.clientY, orig: { ...rect.value } }
    try { (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId) } catch { /* ignore */ }
    window.addEventListener('pointermove', onDragMove)
    window.addEventListener('pointerup', onDragUp)
  }
  function onDragMove(e: PointerEvent) {
    if (!drag) return
    const dx = e.clientX - drag.startX
    const dy = e.clientY - drag.startY
    queueRect(clampRect({ ...drag.orig, x: drag.orig.x + dx, y: drag.orig.y + dy }, min.value))
  }
  function onDragUp() {
    if (!drag) return
    drag = null
    window.removeEventListener('pointermove', onDragMove)
    window.removeEventListener('pointerup', onDragUp)
    flushRect()
    onPersist({ ...rect.value })
  }

  // ===== 调整大小（四角） =====
  type Corner = 'nw' | 'ne' | 'sw' | 'se'
  let resize: { corner: Corner; startX: number; startY: number; orig: FloatingRect } | null = null
  function startResize(corner: Corner, e: PointerEvent) {
    e.preventDefault()
    e.stopPropagation()
    flushRect()
    resize = { corner, startX: e.clientX, startY: e.clientY, orig: { ...rect.value } }
    try { (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId) } catch { /* ignore */ }
    window.addEventListener('pointermove', onResizeMove)
    window.addEventListener('pointerup', onResizeUp)
  }
  function onResizeMove(e: PointerEvent) {
    if (!resize) return
    const dx = e.clientX - resize.startX
    const dy = e.clientY - resize.startY
    const o = resize.orig
    let x = o.x, y = o.y, w = o.w, h = o.h
    if (resize.corner === 'se') { w = o.w + dx; h = o.h + dy }
    else if (resize.corner === 'sw') { w = o.w - dx; x = o.x + dx; h = o.h + dy }
    else if (resize.corner === 'ne') { w = o.w + dx; y = o.y + dy; h = o.h - dy }
    else { w = o.w - dx; x = o.x + dx; y = o.y + dy; h = o.h - dy }
    // 最小尺寸钳制：从左边/上边拖时，保证右下角不动
    if (w < min.value.w) { if (resize.corner === 'sw' || resize.corner === 'nw') x = o.x + o.w - min.value.w; w = min.value.w }
    if (h < min.value.h) { if (resize.corner === 'ne' || resize.corner === 'nw') y = o.y + o.h - min.value.h; h = min.value.h }
    queueRect(clampRect({ x, y, w, h }, min.value))
  }
  function onResizeUp() {
    if (!resize) return
    resize = null
    window.removeEventListener('pointermove', onResizeMove)
    window.removeEventListener('pointerup', onResizeUp)
    flushRect()
    onPersist({ ...rect.value })
  }

  onBeforeUnmount(() => {
    cancelPendingFrame()
    window.removeEventListener('pointermove', onDragMove)
    window.removeEventListener('pointerup', onDragUp)
    window.removeEventListener('pointermove', onResizeMove)
    window.removeEventListener('pointerup', onResizeUp)
    window.removeEventListener('resize', onViewportResize)
  })
  if (typeof window !== 'undefined') {
    window.addEventListener('resize', onViewportResize)
  }

  /** 浮窗的内联样式（left/top/width/height）。 */
  function style(): Record<string, string> {
    const r = rect.value
    return { left: `${r.x}px`, top: `${r.y}px`, width: `${r.w}px`, height: `${r.h}px`, right: 'auto', bottom: 'auto' }
  }

  return { rect, init, style, startDrag, startResize }
}

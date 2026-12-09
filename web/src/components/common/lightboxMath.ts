/**
 * 灯箱缩放的纯数学（与组件解耦，便于单测）。
 *
 * 全部只做数值计算，不碰 DOM：组件负责读尺寸、写响应式状态，这里只回答
 * 「缩到多少」「位移夹到哪」「1:1 是几倍」。
 */

/** 缩放下限：适应窗口 */
export const MIN_SCALE = 1
/** 缩放上限：8x 足够看细节，再大像素就糊了 */
export const MAX_SCALE = 8
/** 判定「已经在放大状态」的容差：浮点乘法后 1 常常变成 0.9999999 */
export const SCALE_EPSILON = 0.01

/** 数值夹取：模块内部工具，不对外暴露（外部用 clampScale / clampPan） */
function clamp(value: number, min: number, max: number): number {
  return value < min ? min : value > max ? max : value
}

/** 把倍率夹进 [MIN_SCALE, MAX_SCALE] */
export function clampScale(scale: number): number {
  return clamp(scale, MIN_SCALE, MAX_SCALE)
}

/**
 * 以视口坐标为锚点缩放后的新位移。
 *
 * 记锚点相对视口中心的偏移 d，缩放前位移 t、倍率比 k = s'/s。
 * 要让锚点处的内容坐标保持不动，新位移满足 t' = d - (d - t) * k。
 */
export function zoomTranslation(
  current: { tx: number; ty: number },
  anchor: { dx: number; dy: number },
  ratio: number,
): { tx: number; ty: number } {
  return {
    tx: anchor.dx - (anchor.dx - current.tx) * ratio,
    ty: anchor.dy - (anchor.dy - current.ty) * ratio,
  }
}

/**
 * 位移边界：放大后图片超出视口的那部分才允许拖动，其余方向归零。
 * 参数都是「图片 1x 时的显示尺寸」与「视口可用尺寸」。
 */
export function panLimit(
  base: { w: number; h: number },
  viewport: { w: number; h: number },
  scale: number,
): { x: number; y: number } {
  if (scale <= MIN_SCALE) return { x: 0, y: 0 }
  return {
    x: Math.max(0, (base.w * scale - viewport.w) / 2),
    y: Math.max(0, (base.h * scale - viewport.h) / 2),
  }
}

/** 夹住位移，不越界 */
export function clampPan(
  value: { tx: number; ty: number },
  limit: { x: number; y: number },
): { tx: number; ty: number } {
  return {
    tx: clamp(value.tx, -limit.x, limit.x),
    ty: clamp(value.ty, -limit.y, limit.y),
  }
}

/**
 * 双击「1:1」所需的倍率：一个 CSS 像素对应一个图片像素。
 * 适应窗口按比例缩放，用宽度算即可；图片比窗口还小时不放大（返回 MIN_SCALE）。
 */
export function oneToOneScale(naturalWidth: number, displayedWidth: number): number {
  if (!Number.isFinite(naturalWidth) || !Number.isFinite(displayedWidth) || displayedWidth <= 0) {
    return MIN_SCALE
  }
  return clampScale(naturalWidth / displayedWidth)
}
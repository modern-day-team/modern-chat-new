import { onMounted, onUnmounted, ref, type Ref } from 'vue'

/**
 * 响应式媒体查询。
 *
 * 只用于「某个入口要不要渲染」这类逻辑判断，纯样式差异仍然写在 CSS 的 `@media` 里
 * （断点与 `assets/grid.css` 同源：480 / 768 / 1024 / 1280）。否则 JS 与 CSS 各存一份
 * 断点，改一处漏一处。
 *
 * 初始值在 setup 阶段同步算出（本项目是纯 SPA，没有 SSR 首帧问题），
 * 避免「挂载后才纠正」导致按钮先闪一下再消失。
 */
export function useMediaQuery(query: string): Readonly<Ref<boolean>> {
  const mq =
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia(query)
      : null
  const matches = ref(mq?.matches ?? false)

  const onChange = (e: MediaQueryListEvent) => {
    matches.value = e.matches
  }

  onMounted(() => mq?.addEventListener('change', onChange))
  onUnmounted(() => mq?.removeEventListener('change', onChange))

  return matches
}

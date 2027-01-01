import { onBeforeUnmount, ref, watch, type Ref } from 'vue'

/**
 * 通话窗口目标：按用户偏好（prefs.callWindowMode）决定把通话浮窗 Teleport 到
 * 页面上（body）还是独立窗口（Document Picture-in-Picture 小窗）。
 *
 * 独立窗口用 `documentPictureInPicture.requestWindow`：Chrome/Edge 116+ 支持，
 * 不支持的浏览器自动回退到页面上。通话结束后自动关闭独立窗口。
 */
interface DocumentPiP {
  requestWindow(options?: { width?: number; height?: number }): Promise<Window>
  window: Window | null
}

function pipApi(): DocumentPiP | null {
  const api = (window as unknown as { documentPictureInPicture?: DocumentPiP }).documentPictureInPicture
  return api ?? null
}

export function pipSupported(): boolean {
  return typeof window !== 'undefined' && !!pipApi()
}

/**
 * 复制当前页面样式到 PiP 窗口（PiP 文档是空白的，需要把 <style>/<link> 与 CSS 变量带过去）。
 * 简化：复制所有样式表文本 + 根节点上的内联 CSS 变量。
 */
function copyStyles(target: Window) {
  const doc = target.document
  // 拷贝 <style> 与 <link rel=stylesheet>（同源可读文本；跨域 link 直接引用同样有效）
  document.querySelectorAll('style, link[rel="stylesheet"]').forEach((node) => {
    try {
      doc.head.appendChild(node.cloneNode(true))
    } catch {
      /* ignore */
    }
  })
  // 主题变量挂在 html/body 上
  doc.documentElement.className = document.documentElement.className
  doc.documentElement.setAttribute('style', document.documentElement.getAttribute('style') ?? '')
  const bodyStyle = document.body.getAttribute('style')
  if (bodyStyle) doc.body.setAttribute('style', bodyStyle)
  doc.body.style.margin = '0'
  doc.body.style.background = 'var(--td-bg-color-container, #111)'
}

/**
 * @param mode 偏好：'overlay'（页面上）| 'window'（独立窗口）
 * @param size 独立窗口尺寸
 * @param activate 当前是否正在通话（false 时关闭独立窗口）
 */
export function useCallWindowTarget(
  mode: Ref<'overlay' | 'window'>,
  size: { width: number; height: number },
  activate: Ref<boolean>,
) {
  /** Teleport 目标：PiP 窗口的 body 或页面 body */
  const target = ref<HTMLElement | string>('body')
  let pipWindow: Window | null = null

  function closePip() {
    if (pipWindow && !pipWindow.closed) {
      try { pipWindow.close() } catch { /* ignore */ }
    }
    pipWindow = null
    target.value = 'body'
  }

  async function openPip() {
    const api = pipApi()
    if (!api || pipWindow) return
    try {
      const win = await api.requestWindow({ width: size.width, height: size.height })
      pipWindow = win
      copyStyles(win)
      target.value = win.document.body
      win.addEventListener('pagehide', () => {
        pipWindow = null
        target.value = 'body'
      })
    } catch {
      /* 被拒绝 / 不支持：保持页面上浮层 */
    }
  }

  watch(
    [mode, activate],
    ([m, on]) => {
      if (on && m === 'window') void openPip()
      else if (!on) closePip()
    },
    { immediate: true },
  )

  onBeforeUnmount(closePip)

  return { target, pipSupported }
}

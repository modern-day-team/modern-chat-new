/**
 * 剪贴板写入统一入口。
 *
 * 为什么不能直接用 `navigator.clipboard.writeText`：该 API 只在安全上下文
 * （https / localhost）可用，内网 `http://` 部署下 `navigator.clipboard`
 * 是 undefined，直接调用会抛错——重构前全站有 5 处这么写，导致内网环境下
 * 「复制」按钮必然失败，只有消息气泡里那一处做了 execCommand 回退。
 *
 * 这里把回退收敛成一处：优先异步 API，失败或不可用时退回
 * `document.execCommand('copy')`（已废弃但在 http 环境的唯一可行方案）。
 */

/** 是否处于可用 clipboard API 的安全上下文。 */
function hasClipboardApi(): boolean {
  return typeof navigator !== 'undefined' && !!navigator.clipboard?.writeText
}

/** execCommand 回退：临时 textarea 选中后复制，无论成败都清理 DOM。 */
function legacyCopy(text: string): boolean {
  if (typeof document === 'undefined') return false
  const ta = document.createElement('textarea')
  ta.value = text
  // 固定在视口内且不可见，避免触发滚动或闪烁
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '0'
  ta.style.opacity = '0'
  document.body.appendChild(ta)
  ta.select()
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  }
  document.body.removeChild(ta)
  return ok
}

/**
 * 写入剪贴板。
 * @returns 是否成功；调用方据此决定提示成功还是失败，不再各自 try/catch。
 */
export async function copyText(text: string): Promise<boolean> {
  if (!text) return false
  if (hasClipboardApi()) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // 权限被拒或非安全上下文：继续走回退
    }
  }
  return legacyCopy(text)
}

/**
 * 生成 UUID v4。
 *
 * 为什么不能直接用 `crypto.randomUUID()`：它**只在安全上下文**（HTTPS / localhost）
 * 可用。用 http://192.168.x.x 或内网域名访问时该方法不存在，调用即抛
 * `TypeError: crypto.randomUUID is not a function`，而调用点通常在消息发送、
 * 插件 RPC 这类关键路径上 —— 异常被上层吞掉后表现为「点了没反应」。
 *
 * 回退顺序：
 * 1. crypto.randomUUID（安全上下文）
 * 2. crypto.getRandomValues 手工拼 v4（非安全上下文同样可用）
 * 3. Math.random 兜底（极旧浏览器 / 无 crypto 时）
 */
export function uuid(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()

  if (c && typeof c.getRandomValues === 'function') {
    const b = new Uint8Array(16)
    c.getRandomValues(b)
    b[6] = (b[6]! & 0x0f) | 0x40 // version 4
    b[8] = (b[8]! & 0x3f) | 0x80 // variant 10
    const hex = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
  }

  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}
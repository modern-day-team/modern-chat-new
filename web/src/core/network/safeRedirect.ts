/**
 * 登录/SSO 回流地址校验：只接受当前站点的站内路径。
 * `//evil.com`、`/\evil.com`、绝对 URL 等一律回退，避免借正常登录流程做开放重定向。
 */
export function safeRedirect(input: unknown, fallback = '/chat'): string {
  if (typeof input !== 'string' || !input) return fallback
  if (!input.startsWith('/') || input.startsWith('//') || input.includes('\\')) return fallback
  // 编码后的反斜线 / 控制字符同样拒绝，避免浏览器解码后变成协议相对 URL。
  try {
    const decoded = decodeURIComponent(input)
    if (decoded.includes('\\')) return fallback
    for (let i = 0; i < decoded.length; i += 1) {
      if (decoded.charCodeAt(i) < 32) return fallback
    }
  } catch {
    return fallback
  }
  return input
}

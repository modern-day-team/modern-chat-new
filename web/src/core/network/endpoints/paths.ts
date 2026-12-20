/**
 * REST 路径构造的唯一入口。
 *
 * 用例层里大量「按 id 定位 + 查询参数」的路径，原先各自写
 * `` `/x/${encodeURIComponent(String(id))}?k=${encodeURIComponent(v)}` ``：
 * 既啰嗦、又容易出现漏编码（id 里带 `/`、`?` 时会拼出错误路径）。
 * 这里把「路径段编码 + 查询串编码」收敛到一个函数，调用点只描述结构：
 *
 * ```ts
 * pathOf('/files', [id])                       // /files/7
 * pathOf('/plugins', [id, 'data'], { key })    // /plugins/7/data?key=...
 * pathOf('/push/subscribe', { endpoint })      // /push/subscribe?endpoint=...
 * ```
 *
 * 查询值一律走 `encodeURIComponent`（而不是 URLSearchParams）：后者的 `+`
 * 表示空格，Go 侧 `c.Query` 会把 `+` 解成空格，含 `+` 的 key / URL 会被改写。
 */
type Segment = string | number
type Query = Record<string, string | number | undefined>

export function pathOf(base: string, query?: Query): string
export function pathOf(base: string, segments: readonly Segment[], query?: Query): string
export function pathOf(
  base: string,
  segmentsOrQuery?: readonly Segment[] | Query,
  maybeQuery?: Query,
): string {
  const segments = Array.isArray(segmentsOrQuery) ? segmentsOrQuery : []
  const query = Array.isArray(segmentsOrQuery) ? maybeQuery : segmentsOrQuery

  let path = base
  for (const segment of segments) {
    path += '/' + encodeURIComponent(String(segment))
  }
  if (query) {
    const parts: string[] = []
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === '') continue
      parts.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(value)))
    }
    if (parts.length > 0) path += '?' + parts.join('&')
  }
  return path
}
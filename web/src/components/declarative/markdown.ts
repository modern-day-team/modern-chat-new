/**
 * Markdown 子集解析器：把原文转成结构化 token，由宿主用 h() 渲染（禁 v-html）。
 *
 * 安全边界：本模块只产出纯数据 token，绝不产出 HTML 字符串；渲染层的链接校验
 * 另有一道（httpUrl）。这里也校验一次是为了让 token 本身不含危险 href，
 * 即使将来换了渲染器也不会退化。
 *
 * 支持的语法（够示例与日常消息用，不追求 CommonMark 全集）：
 *   #/##/### 标题、**加粗**、*斜体*、`行内代码`、```代码块```、
 *   [文字](https://...) 链接、- / * 无序列表、1. 有序列表、> 引用、--- 分隔线、空行分段。
 */

export type MdInline =
  | { kind: 'text'; text: string }
  | { kind: 'strong'; text: string }
  | { kind: 'em'; text: string }
  | { kind: 'code'; text: string }
  | { kind: 'link'; text: string; href: string }

export type MdBlock =
  | { kind: 'heading'; level: 1 | 2 | 3; text: string }
  | { kind: 'paragraph'; text: string }
  | { kind: 'codeblock'; code: string; lang: string }
  | { kind: 'list'; ordered: boolean; items: string[] }
  | { kind: 'quote'; text: string }
  | { kind: 'hr' }

/** 输入长度上限（字符）；超长直接截断，避免超大消息把解析与渲染拖死 */
const MAX_SOURCE_CHARS = 20_000
/** 块数上限；单条消息渲染 200 个块已远超正常需求 */
const MAX_BLOCKS = 200

/** 安全的 http(s) URL：拒绝 javascript:/data:/相对协议等，避免 href 注入 */
export function safeHref(raw: string): string | null {
  const s = raw.trim()
  return /^https?:\/\/[^\s<>"']+$/i.test(s) ? s : null
}

/**
 * 找到链接 URL 的闭合右括号：URL 里可能含成对的括号（如维基条目 a_(b)），
 * 简单 indexOf(')') 会提前截断。这里按括号深度配对，忽略空格分隔的后续文本。
 * 返回 -1 表示未闭合。
 */
function findLinkClose(src: string, from: number): number {
  let depth = 0
  for (let i = from; i < src.length; i += 1) {
    const ch = src[i]
    if (ch === '(') depth += 1
    else if (ch === ')') {
      if (depth === 0) return i
      depth -= 1
    } else if (ch === ' ' || ch === '\n' || ch === '<' || ch === '>') {
      // URL 中不允许空白与尖括号，遇到即视为非法链接（交给 safeHref 也会拒绝）
      return -1
    }
  }
  return -1
}

/**
 * 行内解析：产出 text/strong/em/code/link token 的扁平数组（不做嵌套）。
 * 用简单状态机扫描，避免正则回溯；`**` 优先于 `*`。
 */
export function parseInline(src: string): MdInline[] {
  const out: MdInline[] = []
  let plain = ''
  const flush = () => {
    if (plain) {
      out.push({ kind: 'text', text: plain })
      plain = ''
    }
  }

  let i = 0
  while (i < src.length) {
    const rest = src.slice(i)

    // 行内代码：`code`（不解析内部标记）
    if (rest[0] === '`') {
      const end = rest.indexOf('`', 1)
      if (end > 1) {
        flush()
        out.push({ kind: 'code', text: rest.slice(1, end) })
        i += end + 1
        continue
      }
    }

    // 加粗：**text**
    if (rest.startsWith('**')) {
      const end = rest.indexOf('**', 2)
      if (end > 2) {
        flush()
        out.push({ kind: 'strong', text: rest.slice(2, end) })
        i += end + 2
        continue
      }
    }

    // 链接：[text](https://...)
    if (rest[0] === '[') {
      const closeText = rest.indexOf(']')
      if (closeText > 1 && rest[closeText + 1] === '(') {
        const closeUrl = findLinkClose(rest, closeText + 2)
        if (closeUrl > closeText + 2) {
          const text = rest.slice(1, closeText)
          const href = safeHref(rest.slice(closeText + 2, closeUrl))
          if (href) {
            flush()
            out.push({ kind: 'link', text, href })
            i += closeUrl + 1
            continue
          }
        }
      }
    }

    // 斜体：*text*（单个星号；** 已在上面处理）
    if (rest[0] === '*') {
      const end = rest.indexOf('*', 1)
      if (end > 1) {
        flush()
        out.push({ kind: 'em', text: rest.slice(1, end) })
        i += end + 1
        continue
      }
    }

    plain += src[i]
    i += 1
  }
  flush()
  return out
}

/**
 * 块级解析：按行扫描成 heading/paragraph/codeblock/list/quote/hr。
 * fenced code block 优先（内部一律当纯文本），避免代码块里的 # / - 被误判。
 */
export function parseMarkdown(source: string): MdBlock[] {
  const src = (source ?? '').slice(0, MAX_SOURCE_CHARS).replace(/\r\n?/g, '\n')
  const lines = src.split('\n')
  const blocks: MdBlock[] = []
  let i = 0

  while (i < lines.length && blocks.length < MAX_BLOCKS) {
    const line = lines[i] ?? ''

    // 空行跳过
    if (!line.trim()) {
      i += 1
      continue
    }

    // 围栏代码块 ```
    if (line.trimStart().startsWith('```')) {
      const lang = line.trim().slice(3).trim()
      const code: string[] = []
      i += 1
      while (i < lines.length && !(lines[i] ?? '').trimStart().startsWith('```')) {
        code.push(lines[i] ?? '')
        i += 1
      }
      if (i < lines.length) i += 1 // 跳过结束围栏
      blocks.push({ kind: 'codeblock', code: code.join('\n'), lang })
      continue
    }

    // 分隔线：--- / *** / ___（至少 3 个同类字符）
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      blocks.push({ kind: 'hr' })
      i += 1
      continue
    }

    // 标题：# / ## / ###
    const heading = line.match(/^\s*(#{1,3})\s+(.+)$/)
    if (heading?.[1] && heading[2]) {
      blocks.push({ kind: 'heading', level: heading[1].length as 1 | 2 | 3, text: heading[2] })
      i += 1
      continue
    }

    // 引用：> text（连续行合并为一段）
    if (/^\s*>/.test(line)) {
      const quoted: string[] = []
      while (i < lines.length && /^\s*>/.test(lines[i] ?? '')) {
        quoted.push((lines[i] ?? '').replace(/^\s*>\s?/, ''))
        i += 1
      }
      blocks.push({ kind: 'quote', text: quoted.join('\n') })
      continue
    }

    // 列表：- / * 无序，1. 有序；连续同类型行合并
    const unordered = line.match(/^\s*[-*]\s+(.+)$/)
    const ordered = line.match(/^\s*\d+\.\s+(.+)$/)
    if (unordered || ordered) {
      const isOrdered = !!ordered
      const items: string[] = []
      const pattern = isOrdered ? /^\s*\d+\.\s+(.+)$/ : /^\s*[-*]\s+(.+)$/
      while (i < lines.length && blocks.length < MAX_BLOCKS) {
        const match = (lines[i] ?? '').match(pattern)
        if (!match?.[1]) break
        items.push(match[1])
        i += 1
        if (items.length >= MAX_BLOCKS) break
      }
      blocks.push({ kind: 'list', ordered: isOrdered, items })
      continue
    }

    // 段落：连续非空、非块语法行合并
    const para: string[] = []
    while (i < lines.length && (lines[i] ?? '').trim() && !isBlockStart(lines[i] ?? '')) {
      para.push((lines[i] ?? '').trim())
      i += 1
    }
    if (para.length) blocks.push({ kind: 'paragraph', text: para.join('\n') })
    else i += 1 // 防御：避免 isBlockStart 单行导致死循环
  }

  return blocks
}

/** 判断一行是否是某个块级语法的起始（用于段落合并时截断） */
function isBlockStart(line: string): boolean {
  if (line.trimStart().startsWith('```')) return true
  if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) return true
  if (/^\s*#{1,3}\s+/.test(line)) return true
  if (/^\s*>/.test(line)) return true
  if (/^\s*[-*]\s+/.test(line)) return true
  if (/^\s*\d+\.\s+/.test(line)) return true
  return false
}

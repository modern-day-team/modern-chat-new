import { describe, expect, it } from 'vitest'

import { parseInline, parseMarkdown, safeHref } from './markdown'

describe('safeHref', () => {
  it('只放行 http(s) 绝对地址', () => {
    expect(safeHref('https://example.com/a?b=1')).toBe('https://example.com/a?b=1')
    expect(safeHref(' http://example.com ')).toBe('http://example.com')
  })

  it('拒绝 javascript/data/协议相对等危险地址', () => {
    expect(safeHref('javascript:alert(1)')).toBeNull()
    expect(safeHref('data:text/html,x')).toBeNull()
    expect(safeHref('//evil.com/x')).toBeNull()
    expect(safeHref('/local/path')).toBeNull()
  })
})

describe('parseInline', () => {
  it('解析加粗/斜体/行内代码/链接', () => {
    expect(parseInline('**粗** *斜* `码` [链](https://e.com)')).toEqual([
      { kind: 'strong', text: '粗' },
      { kind: 'text', text: ' ' },
      { kind: 'em', text: '斜' },
      { kind: 'text', text: ' ' },
      { kind: 'code', text: '码' },
      { kind: 'text', text: ' ' },
      { kind: 'link', text: '链', href: 'https://e.com' },
    ])
  })

  it('链接 URL 含成对括号时不被提前截断', () => {
    expect(parseInline('[维基](https://e.com/a_(b))')).toEqual([
      { kind: 'link', text: '维基', href: 'https://e.com/a_(b)' },
    ])
  })

  it('危险链接降级为普通文本，不产出 link token', () => {
    const tokens = parseInline('[点我](javascript:alert(1))')
    expect(tokens.every((t) => t.kind === 'text')).toBe(true)
    expect(tokens).toEqual([{ kind: 'text', text: '[点我](javascript:alert(1))' }])
  })

  it('不成对的标记原样保留', () => {
    expect(parseInline('**未闭合')).toEqual([{ kind: 'text', text: '**未闭合' }])
    expect(parseInline('`未闭合')).toEqual([{ kind: 'text', text: '`未闭合' }])
  })
})

describe('parseMarkdown', () => {
  it('解析各类块级语法', () => {
    const blocks = parseMarkdown([
      '# 标题',
      '第一段 **粗体**',
      '- 甲',
      '- 乙',
      '1. 一',
      '> 引用',
      '---',
      '```js',
      'const x = 1',
      '```',
    ].join('\n'))
    expect(blocks).toEqual([
      { kind: 'heading', level: 1, text: '标题' },
      { kind: 'paragraph', text: '第一段 **粗体**' },
      { kind: 'list', ordered: false, items: ['甲', '乙'] },
      { kind: 'list', ordered: true, items: ['一'] },
      { kind: 'quote', text: '引用' },
      { kind: 'hr' },
      { kind: 'codeblock', code: 'const x = 1', lang: 'js' },
    ])
  })

  it('围栏代码块内的标记不当成块语法', () => {
    const blocks = parseMarkdown('```\n# 不是标题\n- 不是列表\n```')
    expect(blocks).toEqual([{ kind: 'codeblock', code: '# 不是标题\n- 不是列表', lang: '' }])
  })

  it('超长输入被截断，块数有上限', () => {
    const blocks = parseMarkdown(Array.from({ length: 500 }, (_, i) => `段落 ${i}\n`).join(''))
    expect(blocks.length).toBeLessThanOrEqual(200)
  })

  it('兼容 CRLF 与空输入', () => {
    expect(parseMarkdown('')).toEqual([])
    expect(parseMarkdown('# A\r\n段落')).toEqual([
      { kind: 'heading', level: 1, text: 'A' },
      { kind: 'paragraph', text: '段落' },
    ])
  })
})

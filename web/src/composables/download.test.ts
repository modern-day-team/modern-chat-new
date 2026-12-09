// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { fileNameFromUrl, sanitizeFileName, downloadFile } from './download'

/**
 * 下载工具的单测。
 *
 * 只测纯函数（文件名解析 / 清洗）与超时、回退这两个分支——
 * 真实网络与文件落盘由浏览器负责，这里用 stub 替换 fetch / window.open。
 */

describe('fileNameFromUrl', () => {
  it('取 ?name= 里的原始文件名并解码', () => {
    expect(fileNameFromUrl('/uploads/a/b/uuid.bin?name=%E6%8A%A5%E5%91%8A.pdf')).toBe('报告.pdf')
  })

  it('预签名地址的 &name= 也能取到（上传时按 url.includes("?") 拼的是 &）', () => {
    const url = 'https://cdn.example.com/2026/12/uuid?X-Signature=abc&name=%E6%8A%A5%E5%91%8A.docx'
    expect(fileNameFromUrl(url)).toBe('报告.docx')
  })

  it('没有 name 参数时回退到路径末段', () => {
    expect(fileNameFromUrl('https://cdn.example.com/2026/12/uuid-key.txt')).toBe('uuid-key.txt')
    expect(fileNameFromUrl('/uploads/2026/12/uuid-key.txt')).toBe('uuid-key.txt')
  })

  it('URL 带 hash 时不把 hash 混进文件名', () => {
    expect(fileNameFromUrl('https://cdn.example.com/a/report.pdf#page=3')).toBe('report.pdf')
    expect(fileNameFromUrl('/uploads/a/report.pdf?name=plan.pdf#x')).toBe('plan.pdf')
  })

  it('带查询串但没有 name 时仍取路径末段，不含查询参数', () => {
    expect(fileNameFromUrl('https://cdn.example.com/a/uuid.txt?X-Signature=zzz&Expires=1')).toBe('uuid.txt')
  })

  it('name 参数为空串时退回路径末段', () => {
    expect(fileNameFromUrl('https://cdn.example.com/a/uuid.txt?name=')).toBe('uuid.txt')
    expect(fileNameFromUrl('https://cdn.example.com/a/uuid.txt?name=%20')).toBe('uuid.txt')
  })

  it('空地址与纯目录地址用 fallback', () => {
    expect(fileNameFromUrl('')).toBe('file')
    expect(fileNameFromUrl('   ')).toBe('file')
    // 以 / 结尾说明是目录，末段为空 → 用 fallback
    expect(fileNameFromUrl('https://cdn.example.com/a/')).toBe('file')
    expect(fileNameFromUrl('https://cdn.example.com/')).toBe('file')
    expect(fileNameFromUrl('https://cdn.example.com/', '下载')).toBe('下载')
  })

  it('解码失败的百分号编码原样保留', () => {
    expect(fileNameFromUrl('https://cdn.example.com/a/bad%zz.txt')).toBe('bad%zz.txt')
  })
})

describe('sanitizeFileName', () => {
  it('非法字符替换为下划线', () => {
    expect(sanitizeFileName('a\\b/c:d*e?f"g<h>i|j.txt')).toBe('a_b_c_d_e_f_g_h_i_j.txt')
  })

  it('去掉控制字符与前导点', () => {
    expect(sanitizeFileName('a\u0000b\nc.txt')).toBe('abc.txt')
    expect(sanitizeFileName('...hidden.txt')).toBe('hidden.txt')
  })

  it('空名与纯空白用占位名', () => {
    expect(sanitizeFileName('')).toBe('file')
    expect(sanitizeFileName('   ')).toBe('file')
    expect(sanitizeFileName('///')).toBe('___')
  })

  it('超长文件名按码点截断到 120，emoji 不被切出半个代理对', () => {
    const emoji = '😀'.repeat(200)
    const out = sanitizeFileName(emoji)
    expect(Array.from(out)).toHaveLength(120)
    // 每个字符都仍是完整 emoji：长度按码点算等于 120，按 UTF-16 会是 240
    expect(out.length).toBe(240)
    expect(out).toBe(emoji.slice(0, 240))
  })

  it('中英混排超长也按码点截断', () => {
    const name = '报'.repeat(100) + 'a'.repeat(100) + '.txt'
    const out = sanitizeFileName(name)
    expect(Array.from(out)).toHaveLength(120)
    expect(out.endsWith('.txt')).toBe(false)
  })
})

describe('downloadFile', () => {
  const originalFetch = globalThis.fetch
  const originalOpen = window.open

  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    globalThis.fetch = originalFetch
    window.open = originalOpen
    vi.restoreAllMocks()
  })

  it('fetch 失败时回退 window.open，并返回 fallback（两参数打开、opener 置空）', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('cors'))
    const opened = { opener: {} as unknown }
    const openSpy = vi.fn().mockReturnValue(opened)
    window.open = openSpy as unknown as typeof window.open

    const outcome = await downloadFile('https://cdn.example.com/a/uuid.txt?name=a.txt')

    expect(outcome).toBe('fallback')
    // 第三个参数带 noopener 会让规范强制返回 null，这里必须是两参数调用
    expect(openSpy).toHaveBeenCalledWith('https://cdn.example.com/a/uuid.txt?name=a.txt', '_blank')
    expect(opened.opener).toBeNull()
  })

  it('window.open 被拦截时返回 failed', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('cors'))
    window.open = vi.fn().mockReturnValue(null) as unknown as typeof window.open

    expect(await downloadFile('https://cdn.example.com/a/uuid.txt')).toBe('failed')
  })

  it('fallbackOpen=false 时不再新窗口打开', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('cors'))
    const openSpy = vi.fn()
    window.open = openSpy as unknown as typeof window.open

    expect(await downloadFile('https://cdn.example.com/a/uuid.txt', { fallbackOpen: false })).toBe('failed')
    expect(openSpy).not.toHaveBeenCalled()
  })

  it('HTTP 非 2xx 视为失败', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({ ok: false, status: 401 })
    window.open = vi.fn().mockReturnValue(null) as unknown as typeof window.open

    expect(await downloadFile('/uploads/a/uuid.txt')).toBe('failed')
  })

  it('空响应体视为失败（CDN 用 200 返回错误页）', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob([])),
    })
    window.open = vi.fn().mockReturnValue(null) as unknown as typeof window.open

    expect(await downloadFile('/uploads/a/uuid.txt')).toBe('failed')
  })

  it('空地址直接失败，不发请求', async () => {
    const fetchSpy = vi.fn()
    globalThis.fetch = fetchSpy as unknown as typeof fetch

    expect(await downloadFile('   ')).toBe('failed')
    expect(fetchSpy).not.toHaveBeenCalled()
  })

  it('同一地址并发下载第二次返回 busy', async () => {
    let release: (() => void) | undefined
    globalThis.fetch = vi.fn().mockImplementation(
      () =>
        new Promise((resolve) => {
          release = () =>
            resolve({
              ok: true,
              blob: () => Promise.resolve(new Blob(['x'])),
            })
        }),
    )
    // jsdom/happy-dom 里 <a>.click 会触发导航，这里直接抹掉
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:fake')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)

    const first = downloadFile('https://cdn.example.com/a/uuid.txt')
    // 第一次还在飞：第二次同一地址直接 busy，不会重复发请求
    expect(await downloadFile('https://cdn.example.com/a/uuid.txt')).toBe('busy')

    release?.()
    expect(await first).toBe('ok')
  })

  it('30 秒无响应即中止，走回退，且不把地址永久锁在 busy', async () => {
    // 永不 resolve 的 fetch：只有 abort 才能让它结束。
    // 用假定时器把 30s 推过去，比真等 30 秒快得多。
    globalThis.fetch = vi.fn().mockImplementation(
      (_url: string, init?: RequestInit) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new Error('aborted')))
        }),
    )
    const openSpy = vi.fn().mockReturnValue({ opener: {} })
    window.open = openSpy as unknown as typeof window.open

    const pending = downloadFile('https://cdn.example.com/a/slow.bin')
    await vi.advanceTimersByTimeAsync(30_000)

    expect(await pending).toBe('fallback')
    expect(openSpy).toHaveBeenCalledTimes(1)
    // 超时后 inFlight 已清空：同一地址可以再点（第二次同样超时 → fallback）
    const again = downloadFile('https://cdn.example.com/a/slow.bin')
    await vi.advanceTimersByTimeAsync(30_000)
    expect(await again).toBe('fallback')
    expect(openSpy).toHaveBeenCalledTimes(2)
  })
})

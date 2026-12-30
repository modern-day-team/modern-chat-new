// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// 模块依赖 Vue 响应式、上传缓存与站点配置，测试里只关心重试语义，故替换为最小实现。
vi.mock('@/i18n', () => ({
  i18n: { global: { t: (key: string) => key } },
}))
vi.mock('@/composables/uploadCache', () => ({
  cacheUploadedBlob: vi.fn(async () => undefined),
}))
vi.mock('@/stores/site', () => ({
  useSiteStore: () => ({ config: { uploadRelayFallback: false } }),
}))

import { UploadNetworkError, postToPresigned, putToPresigned, uploadWithProgress, withUploadRetry } from './index'

/** 最小 XHR 替身：可脚本化触发 onerror（网络层失败）或 onload（服务端应答）。 */
class FakeXHR {
  static instances: FakeXHR[] = []
  /** 大于 0 时接下来的 send 都按网络层失败处理。 */
  static failTimes = 0
  /** onload 时返回的 HTTP 状态码。 */
  static status = 204

  upload: { onprogress: ((event: ProgressEvent) => void) | null } = { onprogress: null }
  onload: (() => void) | null = null
  onerror: (() => void) | null = null
  ontimeout: (() => void) | null = null
  onloadend: (() => void) | null = null
  onreadystatechange: (() => void) | null = null
  status = 0
  responseText = ''
  response: unknown = null
  responseType = ''
  timeout = 0
  withCredentials = false
  readyState = 0
  method = ''
  url = ''
  aborted = false

  constructor() {
    FakeXHR.instances.push(this)
  }

  open(method: string, url: string): void {
    this.method = method
    this.url = url
  }

  setRequestHeader(): void {}

  getAllResponseHeaders(): string {
    return ''
  }

  send(): void {
    if (FakeXHR.failTimes > 0) {
      FakeXHR.failTimes -= 1
      queueMicrotask(() => this.onerror?.())
      return
    }
    this.status = FakeXHR.status
    this.readyState = 4
    queueMicrotask(() => this.onload?.())
  }

  abort(): void {
    this.aborted = true
  }
}

beforeEach(() => {
  FakeXHR.instances = []
  FakeXHR.failTimes = 0
  FakeXHR.status = 204
  vi.stubGlobal('XMLHttpRequest', FakeXHR)
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('withUploadRetry', () => {
  it('网络层失败会重试，并在后续尝试成功后返回结果', async () => {
    let calls = 0
    const result = await withUploadRetry(
      async () => {
        calls += 1
        if (calls < 3) throw new UploadNetworkError('network down')
        return 'ok'
      },
      { attempts: 3, backoff: () => 0 },
    )
    expect(result).toBe('ok')
    expect(calls).toBe(3)
  })

  it('非网络层错误（服务端 4xx/5xx 等）不重试，直接抛出原始错误', async () => {
    let calls = 0
    await expect(
      withUploadRetry(
        async () => {
          calls += 1
          throw new Error('服务端 403')
        },
        { attempts: 3, backoff: () => 0 },
      ),
    ).rejects.toThrow('服务端 403')
    expect(calls).toBe(1)
  })

  it('重试次数耗尽后抛出最后一次网络错误', async () => {
    let calls = 0
    await expect(
      withUploadRetry(
        async () => {
          calls += 1
          throw new UploadNetworkError('network down')
        },
        { attempts: 3, backoff: () => 0 },
      ),
    ).rejects.toBeInstanceOf(UploadNetworkError)
    expect(calls).toBe(3)
  })

  it('AbortError 原样透传，不触发重试', async () => {
    let calls = 0
    await expect(
      withUploadRetry(
        async () => {
          calls += 1
          throw new DOMException('上传已取消', 'AbortError')
        },
        { attempts: 3, backoff: () => 0 },
      ),
    ).rejects.toMatchObject({ name: 'AbortError' })
    expect(calls).toBe(1)
  })

  it('退避等待期间被取消时立即抛 AbortError，不必等完退避时间', async () => {
    const controller = new AbortController()
    let calls = 0
    const startedAt = Date.now()
    const pending = withUploadRetry(
      async () => {
        calls += 1
        throw new UploadNetworkError('network down')
      },
      { attempts: 3, signal: controller.signal, backoff: () => 5000 },
    )
    setTimeout(() => controller.abort(), 10)
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    expect(Date.now() - startedAt).toBeLessThan(2000)
    expect(calls).toBe(1)
  })

  it('信号在调用前已取消时不再发起请求', async () => {
    const controller = new AbortController()
    controller.abort()
    let calls = 0
    await expect(
      withUploadRetry(
        async () => {
          calls += 1
          return 'ok'
        },
        { attempts: 3, signal: controller.signal, backoff: () => 0 },
      ),
    ).rejects.toMatchObject({ name: 'AbortError' })
    expect(calls).toBe(0)
  })
})

describe('postToPresigned 直传重试', () => {
  it('网络层失败会重试，重试耗尽后给出可操作提示', async () => {
    FakeXHR.failTimes = 99
    await expect(
      postToPresigned('https://cdn.example.com/', { key: 'probe/a', policy: 'p' }, new Blob(['x']), 'a.png'),
    ).rejects.toThrow('upload.directNetworkFailed')
    expect(FakeXHR.instances.length).toBe(3)
  })

  it('服务端返回错误状态时不重试，也不误报为网络问题', async () => {
    FakeXHR.status = 500
    let caught: unknown = null
    try {
      await postToPresigned('https://cdn.example.com/', { key: 'probe/b', policy: 'p' }, new Blob(['x']), 'b.png')
    } catch (error) {
      caught = error
    }
    expect(FakeXHR.instances.length).toBe(1)
    const message = caught instanceof Error ? caught.message : ''
    expect(message).not.toContain('upload.directNetworkFailed')
  })
})

describe('putToPresigned 直传重试与提示', () => {
  it('网络层失败会重试，随后成功返回 true', async () => {
    vi.useFakeTimers()
    let calls = 0
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        calls += 1
        if (calls === 1) throw new TypeError('Failed to fetch')
        return new Response(null, { status: 200 })
      }),
    )
    const pending = putToPresigned('https://cdn.example.com/key', 'image/png', new Blob(['x']))
    await vi.advanceTimersByTimeAsync(600)
    await expect(pending).resolves.toBe(true)
    expect(calls).toBe(2)
  })

  it('网络层失败重试耗尽后给出可操作中文提示，而不是英文 TypeError', async () => {
    vi.useFakeTimers()
    const fetchMock = vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    })
    vi.stubGlobal('fetch', fetchMock)
    const assertion = expect(
      putToPresigned('https://cdn.example.com/key', 'image/png', new Blob(['x'])),
    ).rejects.toThrow('upload.directNetworkFailed')
    await vi.advanceTimersByTimeAsync(2000)
    await assertion
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('提交后移除调用方 abort 监听，避免已完成请求残留回调', async () => {
    const removeSpy = vi.fn()
    const signal = {
      aborted: false,
      addEventListener: vi.fn(),
      removeEventListener: removeSpy,
    } as unknown as AbortSignal
    const pending = uploadWithProgress('/api/upload', new Blob(['x']), { signal })
    await pending
    expect(removeSpy).toHaveBeenCalledWith('abort', expect.any(Function))
  })
})

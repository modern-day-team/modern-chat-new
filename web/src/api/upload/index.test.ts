// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError, configureHttpDeps, getToken, onUnauthorized, setToken } from '@/core/network/http'

import {
  confirmUpload,
  DEFAULT_UPLOAD_TIMEOUT,
  dismissUpload,
  postToPresigned,
  putToPresigned,
  requestPresign,
  UploadNetworkError,
  uploadForm,
  uploadTasks,
  uploadWithProgress,
  withUploadRetry,
} from './index'

/** 默认中文兜底文案（应用未注入 i18n 时 uploadDeps() 的返回值）。 */
const DIRECT_NETWORK_FAILED = '直传对象存储失败：上传地址无法连接'

/** 最小 XHR 替身：可脚本化触发 onerror（网络层失败）、ontimeout（超时）或 onload（服务端应答）。 */
class FakeXHR {
  static instances: FakeXHR[] = []
  /** 大于 0 时接下来的 send 都按网络层失败处理。 */
  static failTimes = 0
  /** 大于 0 时接下来的 send 都按超时处理。 */
  static timeoutTimes = 0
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
    if (FakeXHR.timeoutTimes > 0) {
      FakeXHR.timeoutTimes -= 1
      queueMicrotask(() => this.ontimeout?.())
      return
    }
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
  FakeXHR.timeoutTimes = 0
  FakeXHR.status = 204
  localStorage.clear()
  vi.stubGlobal('XMLHttpRequest', FakeXHR)
})

afterEach(() => {
  configureHttpDeps({ clientHeaders: {} })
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

describe('uploadWithProgress 超时', () => {
  it('默认设置 xhr.timeout，超时按网络层错误结算', async () => {
    FakeXHR.timeoutTimes = 1
    const pending = uploadWithProgress('/api/upload', new Blob(['x']))
    await expect(pending).rejects.toBeInstanceOf(UploadNetworkError)
    expect(FakeXHR.instances[0]!.timeout).toBe(DEFAULT_UPLOAD_TIMEOUT)
  })

  it('可覆盖单次上传超时时间', async () => {
    const pending = uploadWithProgress('/api/upload', new Blob(['x']), { timeout: 1234 })
    await pending
    expect(FakeXHR.instances[0]!.timeout).toBe(1234)
  })
})

describe('postToPresigned 直传重试', () => {
  it('网络层失败会重试，重试耗尽后给出可操作提示', async () => {
    FakeXHR.failTimes = 99
    await expect(
      postToPresigned('https://cdn.example.com/', { key: 'probe/a', policy: 'p' }, new Blob(['x']), 'a.png'),
    ).rejects.toThrow(DIRECT_NETWORK_FAILED)
    expect(FakeXHR.instances.length).toBe(3)
  })

  it('超时同样按网络层失败重试', async () => {
    FakeXHR.timeoutTimes = 99
    await expect(
      postToPresigned('https://cdn.example.com/', { key: 'probe/t', policy: 'p' }, new Blob(['x']), 't.png'),
    ).rejects.toThrow(DIRECT_NETWORK_FAILED)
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
    expect(message).not.toContain('直传对象存储失败')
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
    ).rejects.toThrow(DIRECT_NETWORK_FAILED)
    await vi.advanceTimersByTimeAsync(2000)
    await assertion
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('长时间无响应时按超时中止并重试，耗尽后给出中文提示', async () => {
    vi.useFakeTimers()
    const fetchMock = vi.fn(
      (_url: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError')),
          )
        }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const assertion = expect(
      putToPresigned('https://cdn.example.com/key', 'image/png', new Blob(['x']), { timeout: 1000 }),
    ).rejects.toThrow(DIRECT_NETWORK_FAILED)
    // 3 次尝试：每次 1000ms 超时，前两次之间退避 600ms / 1200ms
    await vi.advanceTimersByTimeAsync(1000)
    await vi.advanceTimersByTimeAsync(600)
    await vi.advanceTimersByTimeAsync(1000)
    await vi.advanceTimersByTimeAsync(1200)
    await vi.advanceTimersByTimeAsync(1000)
    await assertion
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('调用方取消时立即抛 AbortError，不重试', async () => {
    const fetchMock = vi.fn(
      (_url: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError')),
          )
        }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const controller = new AbortController()
    const pending = putToPresigned('https://cdn.example.com/key', 'image/png', new Blob(['x']), {
      signal: controller.signal,
    })
    controller.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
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

describe('上传进度节流', () => {
  it('同一百分比内的进度事件不重复写 reactive 字段，跨百分比才更新', async () => {
    const pending = uploadForm('other', new Blob(['x'.repeat(1000)]), 'a.bin')
    // 让 acquireUploadSlot().then 进入 attempt()，FakeXHR 尚未触发 onload
    await Promise.resolve()
    const task = uploadTasks.find(item => item.kind === 'other')!
    const xhr = FakeXHR.instances[0]!
    const fire = (loaded: number) =>
      xhr.upload.onprogress?.({ lengthComputable: true, loaded, total: 1000 } as ProgressEvent)

    fire(10) // 1%
    expect(task.percent).toBe(1)
    expect(task.loaded).toBe(10)
    fire(14) // 1.4% 仍四舍五入为 1%，节流跳过
    expect(task.loaded).toBe(10)
    fire(20) // 2%
    expect(task.percent).toBe(2)
    expect(task.loaded).toBe(20)

    await pending
    dismissUpload(task.id)
  })
})

describe('presign / confirm 走统一 HTTP 出口', () => {
  it('签发请求携带注入的设备头与调用方取消信号', async () => {
    // 客户端标识请求头由应用层注入（main.ts 调用 configureHttpDeps），内核不再静态生成
    configureHttpDeps({
      clientHeaders: {
        'X-Client-Platform': 'web',
        'X-Client-Type': 'Chrome | Windows',
        'X-Client-Version': '0.19.0',
        'X-Client-Device-ID': 'test-device',
      },
    })
    const fetchMock = vi.fn(
      async (_url: string, _init?: RequestInit) =>
        new Response(JSON.stringify({ supported: false }), { status: 200 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const controller = new AbortController()
    await requestPresign('image', 'a.png', 3, 'image/png', controller.signal)
    const [url, init] = fetchMock.mock.calls[0] ?? []
    expect(url).toBe('/api/upload/presign')
    const headers = init?.headers as Record<string, string>
    expect(headers['X-Client-Platform']).toBe('web')
    expect(headers['X-Client-Device-ID']).toBe('test-device')
    expect(init?.signal).toBeInstanceOf(AbortSignal)
  })

  it('已取消时签发请求不发请求直接抛 AbortError', async () => {
    const fetchMock = vi.fn(async () => new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const controller = new AbortController()
    controller.abort()
    await expect(
      requestPresign('image', 'a.png', 3, 'image/png', controller.signal),
    ).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('confirm 被取消时抛 AbortError（而不是 confirmFailed）', async () => {
    const fetchMock = vi.fn(
      (_url: string, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError')),
          )
        }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const controller = new AbortController()
    const pending = confirmUpload('image', 'k', 1, controller.signal)
    controller.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('401 由统一出口清理登录态并抛 ApiError(401)', async () => {
    setToken('expired-tok')
    const unauthorized = vi.fn()
    onUnauthorized(unauthorized)
    vi.stubGlobal('location', { href: '', pathname: '/app/chat', search: '' })
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ error: '登录已失效' }), { status: 401 })),
    )
    await expect(requestPresign('image', 'a.png', 3, 'image/png')).rejects.toBeInstanceOf(ApiError)
    expect(getToken()).toBe('')
    expect(unauthorized).toHaveBeenCalledTimes(1)
    onUnauthorized(() => {})
  })
})

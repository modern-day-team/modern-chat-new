// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Mock } from 'vitest'

import { ApiError, configureHttpDeps, getToken, http, onUnauthorized, rawFetch, setToken } from './http'

// REST 客户端 http：统一前缀 /api、Bearer 鉴权、错误归一、401 处理、超时。
// 覆盖：ApiError、getToken/setToken、URL 构建、成功/失败归一、网络异常、超时、401 清理、skipAuth。

// ---- mock 基础设施 ----

/** 可编程的 fetch mock，记录调用参数并返回预设 Response。 */
function mockFetch(impl: (url: string, init?: RequestInit) => Response | Promise<Response>) {
  const fn = vi.fn(impl) as Mock<(url: string, init?: RequestInit) => Response | Promise<Response>>
  vi.stubGlobal('fetch', fn)
  return fn
}

/** 捕获 location.href 赋值，避免 happy-dom 真实导航。 */
function stubLocation(pathname = '/app/chat', search = '') {
  const captured = { href: '', pathname, search, assign: vi.fn(), replace: vi.fn() }
  vi.stubGlobal('location', captured)
  return captured
}

let unauthorizedSpy: Mock<() => void>

beforeEach(() => {
  localStorage.clear()
  unauthorizedSpy = vi.fn(() => {})
  onUnauthorized(unauthorizedSpy)
})

afterEach(() => {
  configureHttpDeps({ clientHeaders: {} })
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

// ---- ApiError ----

describe('ApiError', () => {
  it('携带 status 与 message，name 为 ApiError', () => {
    const err = new ApiError(400, '用户名或密码错误')
    expect(err).toBeInstanceOf(Error)
    expect(err.name).toBe('ApiError')
    expect(err.status).toBe(400)
    expect(err.message).toBe('用户名或密码错误')
  })

  it('status=0 表示网络层失败（非 HTTP 状态码）', () => {
    const err = new ApiError(0, '网络连接失败，请检查网络后重试')
    expect(err.status).toBe(0)
  })
})

// ---- token 存取 ----

describe('token 存取', () => {
  it('初始无 token 返回空串', () => {
    expect(getToken()).toBe('')
  })

  it('setToken 写入后 getToken 可取回', () => {
    setToken('abc123')
    expect(getToken()).toBe('abc123')
  })

  it('setToken 空串清除 token', () => {
    setToken('abc123')
    setToken('')
    expect(getToken()).toBe('')
  })
})

// ---- URL 构建 ----

describe('URL 构建', () => {
  it('无 query 时只拼 /api 前缀', async () => {
    const fetchMock = mockFetch(() => new Response(JSON.stringify({ ok: true }), { status: 200 }))
    await http.get<{ ok: boolean }>('/me')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url] = fetchMock.mock.calls[0] ?? []
    expect(url).toBe('/api/me')
  })

  it('带 query 时拼接参数，跳过 undefined 与空串', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/users/search', { kw: 'alice', page: undefined, empty: '', size: 10 })
    const [url] = fetchMock.mock.calls[0] ?? []
    // undefined 与空串被跳过，只保留 kw 与 size
    expect(url).toBe('/api/users/search?kw=alice&size=10')
  })

  it('数字与布尔 query 值被正确字符串化', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/x', { a: 5, b: true })
    const [url] = fetchMock.mock.calls[0] ?? []
    expect(url).toBe('/api/x?a=5&b=true')
  })
})

// ---- 鉴权头 ----

describe('鉴权头', () => {
  it('有 token 时携带 Bearer 头', async () => {
    setToken('tok-1')
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/me')
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['Authorization']).toBe('Bearer tok-1')
  })

  it('无 token 时不携带 Authorization 头', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/me')
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['Authorization']).toBeUndefined()
  })

  it('skipAuth 时即使有 token 也不携带 Authorization', async () => {
    setToken('tok-1')
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    // skipAuth 公开接口
    await http.post('/auth/login', { u: 1 }, { skipAuth: true })
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['Authorization']).toBeUndefined()
  })
})

// ---- 成功响应 ----

describe('成功响应', () => {
  it('2xx 返回解析后的 JSON', async () => {
    mockFetch(() => new Response(JSON.stringify({ token: 't', user: { id: 1 } }), { status: 200 }))
    const res = await http.post<{ token: string }>('/auth/login', { u: 1 })
    expect(res.token).toBe('t')
  })

  it('POST 默认携带 JSON body 与 Content-Type', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.post('/x', { a: 1 })
    const [, init] = fetchMock.mock.calls[0] ?? []
    expect(init?.method).toBe('POST')
    expect(init?.body).toBe(JSON.stringify({ a: 1 }))
    const headers = init?.headers as Record<string, string>
    expect(headers['Content-Type']).toBe('application/json')
  })
})

// ---- 失败归一 ----

describe('失败归一', () => {
  it('非 2xx 且带 error 字段时抛出 ApiError(status, error)', async () => {
    mockFetch(() => new Response(JSON.stringify({ error: '用户名或密码错误' }), { status: 400 }))
    await expect(http.post('/auth/login', { u: 1 })).rejects.toMatchObject({
      status: 400,
      message: '用户名或密码错误',
    })
  })

  it('非 2xx 且无 error 字段时回退为「请求失败（status）」', async () => {
    mockFetch(() => new Response(JSON.stringify({}), { status: 500 }))
    await expect(http.get('/x')).rejects.toMatchObject({
      status: 500,
      message: '请求失败（500）',
    })
  })

  it('响应体非 JSON 时不崩溃，回退为「请求失败（status）」', async () => {
    mockFetch(() => new Response('not-json', { status: 502 }))
    await expect(http.get('/x')).rejects.toMatchObject({
      status: 502,
      message: '请求失败（502）',
    })
  })

  // 网关错误页/被截断的响应常以 2xx + HTML 返回：不能把 {} 当数组下发
  it('2xx 但响应体不是 JSON 时抛 502，而不是把 {} 当结果', async () => {
    mockFetch(() => new Response('<html>bad gateway</html>', { status: 200 }))
    await expect(http.get('/conversations')).rejects.toMatchObject({
      status: 502,
      message: '服务返回了无法解析的响应',
    })
  })

  it('2xx 但响应体是标量 JSON 时同样拒绝', async () => {
    mockFetch(() => new Response('true', { status: 200 }))
    await expect(http.get('/conversations')).rejects.toMatchObject({
      status: 502,
      message: '服务返回了非对象响应',
    })
  })
})

// ---- 网络异常 ----

describe('网络异常', () => {
  it('fetch 抛出（非 Abort）时归一为网络连接失败', async () => {
    mockFetch(() => {
      throw new TypeError('Failed to fetch')
    })
    await expect(http.get('/x')).rejects.toMatchObject({
      status: 0,
      message: '网络连接失败，请检查网络后重试',
    })
  })
})

// ---- 401 处理 ----

describe('401 处理', () => {
  it('401 清除 token、触发未授权回调并抛 ApiError(401)', async () => {
    setToken('expired-tok')
    stubLocation()
    mockFetch(() => new Response(JSON.stringify({ error: '登录已失效' }), { status: 401 }))

    await expect(http.get('/me')).rejects.toMatchObject({
      status: 401,
      message: '登录已失效，请重新登录',
    })
    // token 被清除
    expect(getToken()).toBe('')
    // 未授权回调被触发
    expect(unauthorizedSpy).toHaveBeenCalledTimes(1)
  })

  it('skipAuth 的 401 不清除 token、不触发回调', async () => {
    setToken('keep-me')
    stubLocation()
    mockFetch(() => new Response(JSON.stringify({ error: '票据失效' }), { status: 401 }))

    await expect(http.post('/auth/migrate-login', { t: 1 }, { skipAuth: true })).rejects.toMatchObject({
      status: 401,
      message: '票据失效',
    })
    // skipAuth：token 保留，回调不触发
    expect(getToken()).toBe('keep-me')
    expect(unauthorizedSpy).not.toHaveBeenCalled()
  })
})

// ---- 调用方取消 ----

describe('调用方取消（AbortSignal）', () => {
  it('进行中的请求被取消时抛 AbortError，不误报为超时 ApiError', async () => {
    mockFetch(
      (_url, init) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
        }),
    )
    const controller = new AbortController()
    const pending = http.getAbortable('/x', undefined, controller.signal)
    controller.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('已取消的信号在发请求前直接拒绝', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    const controller = new AbortController()
    controller.abort()
    await expect(http.getAbortable('/x', undefined, controller.signal)).rejects.toMatchObject({
      name: 'AbortError',
    })
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('rawFetch 支持调用方取消信号：预取消不发请求、进行中取消抛 AbortError', async () => {
    const pre = new AbortController()
    pre.abort()
    const fetchMock = mockFetch(
      (_url, init) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
        }),
    )
    await expect(rawFetch('/api/raw', { signal: pre.signal })).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchMock).not.toHaveBeenCalled()

    const live = new AbortController()
    const pending = rawFetch('/api/raw', { signal: live.signal })
    live.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('rawFetch 正常响应照常返回，并清理调用方信号监听', async () => {
    const controller = new AbortController()
    const removeSpy = vi.spyOn(controller.signal, 'removeEventListener')
    mockFetch(() => new Response('ok', { status: 200 }))
    const res = await rawFetch('/api/raw', { signal: controller.signal })
    expect(res.status).toBe(200)
    expect(removeSpy).toHaveBeenCalledWith('abort', expect.any(Function))
  })
})

// ---- 401 单飞 ----

describe('401 并发单飞', () => {
  it('并发 401 只清理登录态、只回调一次、只跳转一次，各请求仍各自抛 ApiError(401)', async () => {
    setToken('expired-tok')
    const unauthorized = vi.fn(() => {})
    onUnauthorized(unauthorized)
    const loc = stubLocation('/app/chat')
    let hrefWrites = 0
    let href = loc.href
    Object.defineProperty(loc, 'href', {
      get: () => href,
      set: (value: string) => {
        hrefWrites += 1
        href = value
      },
      configurable: true,
    })
    mockFetch(() => new Response(JSON.stringify({ error: '登录已失效' }), { status: 401 }))

    const settled = await Promise.allSettled([
      http.get('/me'),
      http.get('/conversations'),
      rawFetch('/api/site'),
    ])
    expect(settled.every(result => result.status === 'rejected')).toBe(true)
    for (const result of settled) {
      if (result.status === 'rejected') expect(result.reason).toMatchObject({ status: 401 })
    }
    expect(unauthorized).toHaveBeenCalledTimes(1)
    expect(hrefWrites).toBe(1)
    expect(getToken()).toBe('')
  })

  it('重新登录写入新 token 后，下一次 401 会再次触发清理与跳转', async () => {
    // 上一个用例已把单飞标记置位；写入新会话的 token 应复位
    setToken('session-2')
    const unauthorized = vi.fn(() => {})
    onUnauthorized(unauthorized)
    stubLocation('/app/chat')
    mockFetch(() => new Response(JSON.stringify({ error: '登录已失效' }), { status: 401 }))

    await expect(http.get('/me')).rejects.toMatchObject({ status: 401 })
    expect(unauthorized).toHaveBeenCalledTimes(1)
    expect(getToken()).toBe('')
  })
})

// ---- 客户端标识注入 ----

describe('客户端标识注入', () => {
  it('未注入时不携带 X-Client-* 头', async () => {
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/me')
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['X-Client-Platform']).toBeUndefined()
    expect(headers['X-Client-Device-ID']).toBeUndefined()
  })

  it('configureHttpDeps 注入的请求头同时用于 request() 与 rawFetch()', async () => {
    configureHttpDeps({
      clientHeaders: {
        'X-Client-Platform': 'web',
        'X-Client-Type': 'Chrome | Windows',
        'X-Client-Version': '0.19.0',
        'X-Client-Device-ID': 'dev-1',
      },
    })
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/me')
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['X-Client-Type']).toBe('Chrome | Windows')
    expect(headers['X-Client-Device-ID']).toBe('dev-1')

    const rawMock = mockFetch(() => new Response('ok', { status: 200 }))
    await rawFetch('/api/site')
    const [, rawInit] = rawMock.mock.calls[0] ?? []
    const rawHeaders = rawInit?.headers as Record<string, string>
    expect(rawHeaders['X-Client-Version']).toBe('0.19.0')
    expect(rawHeaders['X-Client-Device-ID']).toBe('dev-1')
  })

  it('注入时拷贝，外部修改原对象不影响已注入的请求头', async () => {
    const source: Record<string, string> = { 'X-Client-Type': 'Firefox | Linux' }
    configureHttpDeps({ clientHeaders: source })
    source['X-Client-Type'] = 'changed'
    const fetchMock = mockFetch(() => new Response('{}', { status: 200 }))
    await http.get('/me')
    const [, init] = fetchMock.mock.calls[0] ?? []
    const headers = init?.headers as Record<string, string>
    expect(headers['X-Client-Type']).toBe('Firefox | Linux')
  })
})

// ---- 401 竞态：旧会话的在途 401 不能清掉新登录令牌（多标签页 / 网页 + PC 客户端并用）----

describe('401 竞态保护', () => {
  it('用旧令牌发出的请求迟到返回 401：不清新令牌、不触发登出回调', async () => {
    stubLocation()
    setToken('old-token')
    let resolveFetch!: (res: Response) => void
    vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>((resolve) => { resolveFetch = resolve })))
    const pending = http.get('/me')
    // 请求在途期间，另一标签页 / 客户端重新登录写入了新令牌
    setToken('new-token')
    resolveFetch(new Response(JSON.stringify({ error: '该设备已退出登录' }), { status: 401 }))
    await expect(pending).rejects.toMatchObject({ status: 401 })
    expect(getToken()).toBe('new-token')
    expect(unauthorizedSpy).not.toHaveBeenCalled()
  })

  it('用当前令牌发出的请求返回 401：照旧清登录态并回调', async () => {
    stubLocation()
    setToken('cur-token')
    mockFetch(() => new Response(JSON.stringify({ error: '登录已失效' }), { status: 401 }))
    await expect(http.get('/me')).rejects.toMatchObject({ status: 401 })
    expect(getToken()).toBe('')
    expect(unauthorizedSpy).toHaveBeenCalledTimes(1)
  })
})

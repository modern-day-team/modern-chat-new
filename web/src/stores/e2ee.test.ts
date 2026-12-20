// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  getConvKey: vi.fn(),
  getIdentity: vi.fn(),
  putIdentity: vi.fn(),
}))

vi.mock('@/core/network/endpoints', () => ({
  e2eeApi: {
    getConvKey: mocks.getConvKey,
    getIdentity: mocks.getIdentity,
    putIdentity: mocks.putIdentity,
  },
  convApi: { members: vi.fn() },
}))

import { base64UrlToBytes, bytesToBase64Url } from '@/core/crypto/encoding'
import { extractUploadRefs, LEGACY_IK_KEY, useE2EEStore } from './e2ee'

describe('E2EE 加密内容媒体引用提取', () => {
  it('提取并去重 /uploads/ 路径', () => {
    const json = JSON.stringify({
      items: [{ c: '/uploads/a/b.png' }, { c: '/uploads/c.mp4' }, { c: '/uploads/a/b.png' }],
      text: '见 /uploads/d/e.webp 和 https://cdn.example.com/x.png',
    })
    expect(extractUploadRefs(json)).toEqual([
      '/uploads/a/b.png',
      '/uploads/c.mp4',
      '/uploads/d/e.webp',
    ])
    expect(extractUploadRefs('普通文本')).toEqual([])
  })
})

describe('E2EE 取钥并发合并', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    mocks.getConvKey.mockReset()
    mocks.getIdentity.mockReset()
    mocks.putIdentity.mockReset()
  })

  it('同一会话的 30 个并发 ensureKey 只发一次请求，落定后可重新取钥', async () => {
    let resolveInfo!: (value: { enabled: boolean; found: boolean }) => void
    mocks.getConvKey.mockReturnValue(
      new Promise((resolve) => {
        resolveInfo = resolve
      }),
    )
    const store = useE2EEStore()
    store.identity = 'A'.repeat(43)

    const pending = Array.from({ length: 30 }, () => store.ensureKey(42))
    expect(mocks.getConvKey).toHaveBeenCalledTimes(1)

    resolveInfo({ enabled: true, found: false })
    await expect(Promise.all(pending)).resolves.toEqual(Array(30).fill(false))

    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false })
    await expect(store.ensureKey(42)).resolves.toBe(false)
    expect(mocks.getConvKey).toHaveBeenCalledTimes(2)
  })

  it('不同会话互不阻塞', async () => {
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false })
    const store = useE2EEStore()
    store.identity = 'A'.repeat(43)

    await Promise.all([store.ensureKey(1), store.ensureKey(2)])
    expect(mocks.getConvKey).toHaveBeenCalledTimes(2)
    expect(mocks.getConvKey.mock.calls.map(([id]) => id)).toEqual([1, 2])
  })

  it('登出后在途取钥结果不得回填开关或本地密钥', async () => {
    let resolveInfo!: (value: { enabled: boolean; found: boolean }) => void
    mocks.getConvKey.mockReturnValue(
      new Promise((resolve) => {
        resolveInfo = resolve
      }),
    )
    localStorage.setItem('mc_e2ee_ck_42', 'stale-account-key')
    const store = useE2EEStore()
    store.identity = 'A'.repeat(43)

    const pending = store.ensureKey(42)
    store.resetRuntime()
    resolveInfo({ enabled: true, found: false })

    await expect(pending).resolves.toBe(false)
    expect(store.isEnabled(42)).toBe(false)
  })

  it('登出后在途开关刷新不得回填新会话状态', async () => {
    let resolveInfo!: (value: { enabled: boolean; found: boolean }) => void
    mocks.getConvKey.mockReturnValue(
      new Promise((resolve) => {
        resolveInfo = resolve
      }),
    )
    const store = useE2EEStore()

    const pending = store.refreshEnabled(7)
    store.resetRuntime()
    resolveInfo({ enabled: true, found: false })

    await expect(pending).resolves.toBe(false)
    expect(store.isEnabled(7)).toBe(false)
  })

  it('refreshEnabled 取到的托管密钥直接复用，随后 ensureKey 不再请求', async () => {
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: 'B'.repeat(43) })
    const store = useE2EEStore()

    await expect(store.refreshEnabled(9)).resolves.toBe(true)
    await expect(store.ensureKey(9)).resolves.toBe(true)
    expect(mocks.getConvKey).toHaveBeenCalledTimes(1)
  })

  it('refreshEnabled 取到的密钥可直接加解密且不再请求取钥', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()

    await expect(store.refreshEnabled(3)).resolves.toBe(true)
    const enc = await store.encrypt(3, 'hello e2ee', 'msg')
    expect(enc).toBeTruthy()
    await expect(store.decrypt(3, enc!, 'msg')).resolves.toBe('hello e2ee')
    expect(mocks.getConvKey).toHaveBeenCalledTimes(1)
  })

  it('取得解密槽后被取消不会泄漏槽位', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    const enc = await store.encrypt(3, 'slot check', 'msg')
    expect(enc).toBeTruthy()

    // 连续多次在取得槽位后立即取消：每次都必须归还槽位，否则超过并发上限后
    // 后续解密会永久排队。
    for (let i = 0; i < 32; i += 1) {
      const controller = new AbortController()
      const pending = store.decrypt(3, enc!, 'msg', { signal: controller.signal })
      controller.abort()
      await expect(pending).resolves.toBeNull()
    }
    const result = await Promise.race([
      store.decrypt(3, enc!, 'msg'),
      new Promise<string | null>((resolve) => setTimeout(() => resolve(null), 1000)),
    ])
    expect(result).toBe('slot check')
  })

  it('全局开关关闭后 isEnabled 返回 false，重新开启后恢复', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    expect(store.isEnabled(3)).toBe(true)
    const enc = await store.encrypt(3, 'x', 'msg')
    expect(enc).toBeTruthy()

    store.setGlobalEnabled(false)
    expect(store.isEnabled(3)).toBe(false)
    expect(await store.encrypt(3, 'x', 'msg')).toBeNull()
    // 已缓存密钥仍保留用于解密历史密文
    expect(await store.decrypt(3, enc!, 'msg')).toBe('x')

    store.setGlobalEnabled(true)
    expect(store.isEnabled(3)).toBe(true)
  })

  it('已缓存密钥时 TTL 内重复 refreshEnabled 不再请求取钥', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await expect(store.refreshEnabled(3)).resolves.toBe(true)
    await expect(store.refreshEnabled(3)).resolves.toBe(true)
    expect(mocks.getConvKey).toHaveBeenCalledTimes(1)
  })

  it('历史优先级解密路径可用', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    const enc = await store.encrypt(3, 'history path', 'msg')
    await expect(store.decrypt(3, enc!, 'msg', { priority: 'history' })).resolves.toBe(
      'history path',
    )
  })

  it('密钥已就绪时密文损坏直接失败，不再等待 5 次退避', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    const enc = await store.encrypt(3, 'deterministic fail', 'msg')
    expect(enc).toBeTruthy()
    const raw = base64UrlToBytes(enc!.slice('enc1.'.length))
    raw[raw.length - 1] = raw[raw.length - 1]! ^ 0xff
    const bad = 'enc1.' + bytesToBase64Url(raw)
    const started = Date.now()
    await expect(store.decrypt(3, bad, 'msg')).resolves.toBeNull()
    expect(Date.now() - started).toBeLessThan(300)
  })

  it('登出清空内存身份与加密能力', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    store.identity = 'A'.repeat(43)
    store.resetRuntime()
    expect(store.hasIdentity).toBe(false)
    expect(store.isEnabled(3)).toBe(false)
    expect(await store.encrypt(3, 'x', 'msg')).toBeNull()
  })

  it('检测到旧版 localStorage 明文身份时引导解锁而非创建新身份', async () => {
    localStorage.setItem(LEGACY_IK_KEY, 'legacy-plaintext-identity')
    const store = useE2EEStore()
    await expect(store.hasLocalIdentity()).resolves.toBe(true)
  })

  it('服务端已注册身份时拒绝创建新身份覆盖', async () => {
    mocks.getIdentity.mockResolvedValue({ registered: true, backup: 'x', publicKey: 'y' })
    const store = useE2EEStore()
    await expect(store.createIdentity('password123')).rejects.toThrow()
    expect(mocks.putIdentity).not.toHaveBeenCalled()
  })

  it('登出清理旧版 localStorage 明文会话密钥残留', () => {
    localStorage.setItem('mc_e2ee_ck_9', 'stale-plaintext-key')
    const store = useE2EEStore()
    store.resetRuntime()
    expect(localStorage.getItem('mc_e2ee_ck_9')).toBeNull()
  })

  it('refreshEnabled 与 ensureKey 并发时共用同一请求', async () => {
    let resolveInfo!: (value: { enabled: boolean; found: boolean; key: string }) => void
    mocks.getConvKey.mockReturnValue(
      new Promise((resolve) => {
        resolveInfo = resolve
      }),
    )
    const store = useE2EEStore()

    const refresh = store.refreshEnabled(5)
    const ensure = store.ensureKey(5)
    expect(mocks.getConvKey).toHaveBeenCalledTimes(1)
    resolveInfo({ enabled: true, found: false, key: 'C'.repeat(43) })

    await expect(refresh).resolves.toBe(true)
    await expect(ensure).resolves.toBe(true)
  })
})

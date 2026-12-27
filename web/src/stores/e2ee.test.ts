// @vitest-environment happy-dom
import 'fake-indexeddb/auto'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  getConvKey: vi.fn(),
  getIdentity: vi.fn(),
  putIdentity: vi.fn(),
  rotateConvKey: vi.fn(),
}))

vi.mock('@/core/network/endpoints', () => ({
  e2eeApi: {
    getConvKey: mocks.getConvKey,
    getIdentity: mocks.getIdentity,
    putIdentity: mocks.putIdentity,
    rotateConvKey: mocks.rotateConvKey,
  },
  convApi: { members: vi.fn() },
}))

import { base64UrlToBytes, bytesToBase64Url } from '@/core/codec/bytes'
import { encryptContent } from '@/optional/e2ee/message'
import { generateIdentityKey } from '@/optional/e2ee/identity'
import { wrapConversationKey } from '@/optional/e2ee/conversation'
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
  beforeEach(async () => {
    setActivePinia(createPinia())
    localStorage.clear()
    mocks.getConvKey.mockReset()
    mocks.getIdentity.mockReset()
    mocks.putIdentity.mockReset()
    mocks.rotateConvKey.mockReset()
    await new Promise<void>((resolve) => {
      const req = indexedDB.deleteDatabase('modernchat-e2ee')
      req.onsuccess = req.onerror = req.onblocked = () => resolve()
    })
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
    const timeoutSpy = vi.spyOn(globalThis, 'setTimeout')
    try {
      await expect(store.decrypt(3, bad, 'msg')).resolves.toBeNull()
      expect(timeoutSpy).not.toHaveBeenCalled()
    } finally {
      timeoutSpy.mockRestore()
    }
  })

  it('托管 CK 与旧包装 CK 不同时回退旧 CK 解密历史密文', async () => {
    const sender = generateIdentityKey()
    const me = generateIdentityKey()
    const legacyCk = crypto.getRandomValues(new Uint8Array(32))
    const wrapped = await wrapConversationKey(legacyCk, sender.privateKey, me.publicKey, 3)
    const escrowCk = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({
      enabled: true,
      found: true,
      fromPublicKey: sender.publicKey,
      wrappedKey: wrapped,
      key: escrowCk,
    })
    const store = useE2EEStore()
    store.identity = bytesToBase64Url(me.privateKey)
    const oldEnc = await encryptContent('old history', legacyCk, 3, 'msg')
    await store.refreshEnabled(3)
    await expect(store.decrypt(3, oldEnc, 'msg')).resolves.toBe('old history')
    // 新消息仍用托管 CK 加密
    const newEnc = await store.encrypt(3, 'new history', 'msg')
    await expect(store.decrypt(3, newEnc!, 'msg')).resolves.toBe('new history')
  })

  it('旧版明文身份迁移前校验服务端已注册公钥', async () => {
    const me = generateIdentityKey()
    localStorage.setItem(LEGACY_IK_KEY, bytesToBase64Url(me.privateKey))
    mocks.getIdentity.mockResolvedValue({
      registered: true,
      publicKey: bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32))),
      backup: 'x',
    })
    const deriveSpy = vi.spyOn(globalThis.crypto.subtle, 'deriveKey')
    const store = useE2EEStore()
    try {
      await expect(store.unlockLocal('password123')).rejects.toThrow(
        '旧身份与服务端已注册公钥不一致',
      )
      // 拒绝时不得清理旧身份，也不得写入本地加密身份或派生口令备份
      expect(localStorage.getItem(LEGACY_IK_KEY)).not.toBeNull()
      expect(store.hasIdentity).toBe(false)
      expect(deriveSpy).not.toHaveBeenCalled()
      localStorage.removeItem(LEGACY_IK_KEY)
      await expect(store.hasLocalIdentity()).resolves.toBe(false)
    } finally {
      deriveSpy.mockRestore()
    }
  })

  it('服务端已注册但公钥为空时同样拒绝迁移旧身份', async () => {
    const me = generateIdentityKey()
    localStorage.setItem(LEGACY_IK_KEY, bytesToBase64Url(me.privateKey))
    mocks.getIdentity.mockResolvedValue({ registered: true, publicKey: '', backup: 'x' })
    const store = useE2EEStore()
    await expect(store.unlockLocal('password123')).rejects.toThrow('旧身份与服务端已注册公钥不一致')
    expect(localStorage.getItem(LEGACY_IK_KEY)).not.toBeNull()
  })

  it('服务端公钥匹配时旧身份正常迁移并清理明文', async () => {
    const me = generateIdentityKey()
    localStorage.setItem(LEGACY_IK_KEY, bytesToBase64Url(me.privateKey))
    mocks.getIdentity.mockResolvedValue({ registered: true, publicKey: me.publicKey, backup: 'x' })
    const store = useE2EEStore()
    await expect(store.unlockLocal('password123')).resolves.toBe(true)
    expect(store.identity).toBe(bytesToBase64Url(me.privateKey))
    expect(localStorage.getItem(LEGACY_IK_KEY)).toBeNull()
    // 本地加密身份已写入 IndexedDB
    await expect(store.hasLocalIdentity()).resolves.toBe(true)
  })

  it('服务端未注册身份时允许迁移旧身份', async () => {
    const me = generateIdentityKey()
    localStorage.setItem(LEGACY_IK_KEY, bytesToBase64Url(me.privateKey))
    mocks.getIdentity.mockResolvedValue({ registered: false, publicKey: '', backup: '' })
    const store = useE2EEStore()
    await expect(store.unlockLocal('password123')).resolves.toBe(true)
    expect(localStorage.getItem(LEGACY_IK_KEY)).toBeNull()
  })

  it('旧 CK 回退挂载在开关变化后不会回填', async () => {
    const sender = generateIdentityKey()
    const me = generateIdentityKey()
    const legacyCk = crypto.getRandomValues(new Uint8Array(32))
    const wrapped = await wrapConversationKey(legacyCk, sender.privateKey, me.publicKey, 3)
    const escrowCk = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({
      enabled: true,
      found: true,
      fromPublicKey: sender.publicKey,
      wrappedKey: wrapped,
      key: escrowCk,
    })
    const store = useE2EEStore()
    store.identity = bytesToBase64Url(me.privateKey)
    const oldEnc = await encryptContent('old history', legacyCk, 3, 'msg')

    // 拦截旧包装密钥解密：在旧 CK 挂载完成前插入一次开关变化
    const realDecrypt = globalThis.crypto.subtle.decrypt.bind(globalThis.crypto.subtle)
    let release!: () => void
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    let calls = 0
    const spy = vi
      .spyOn(globalThis.crypto.subtle, 'decrypt')
      .mockImplementation(async (algo, key, data) => {
        calls += 1
        if (calls === 1) await gate
        return realDecrypt(algo, key, data)
      })
    try {
      const pending = store.refreshEnabled(3)
      for (let i = 0; i < 100 && calls === 0; i += 1) {
        await new Promise((r) => setTimeout(r, 1))
      }
      expect(calls).toBe(1)
      // 开关变化：forgetKey 清理缓存并递增会话密钥版本
      store.applyRemoteState(3, false)
      release()
      await pending
      // 重新取到同一托管 CK：旧 CK 未被回填，旧密文不应再能解密
      mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: escrowCk })
      await expect(store.decrypt(3, oldEnc, 'msg')).resolves.toBeNull()
    } finally {
      spy.mockRestore()
    }
  })

  it('取钥阶段临时失败仍按退避重试并最终解密成功', async () => {
    const ckBytes = crypto.getRandomValues(new Uint8Array(32))
    const ck = bytesToBase64Url(ckBytes)
    const enc = await encryptContent('retry ok', ckBytes, 3, 'msg')
    mocks.getConvKey
      .mockRejectedValueOnce(new Error('network'))
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await expect(store.decrypt(3, enc, 'msg')).resolves.toBe('retry ok')
    expect(mocks.getConvKey).toHaveBeenCalledTimes(3)
  })

  it('解密队列 realtime 优先于 history 且 abort 可移出队列', async () => {
    const ck = bytesToBase64Url(crypto.getRandomValues(new Uint8Array(32)))
    mocks.getConvKey.mockResolvedValue({ enabled: true, found: false, key: ck })
    const store = useE2EEStore()
    await store.refreshEnabled(3)
    const encA = (await store.encrypt(3, 'a', 'msg'))!
    const encB = (await store.encrypt(3, 'b', 'msg'))!
    const encC = (await store.encrypt(3, 'c', 'msg'))!
    const encD = (await store.encrypt(3, 'd', 'msg'))!
    const realDecrypt = globalThis.crypto.subtle.decrypt.bind(globalThis.crypto.subtle)
    const releases: Array<() => void> = []
    let calls = 0
    const spy = vi
      .spyOn(globalThis.crypto.subtle, 'decrypt')
      .mockImplementation((algo, key, data) => {
        calls += 1
        if (calls <= 16) {
          return new Promise((resolve) => {
            releases.push(() => resolve(realDecrypt(algo, key, data)))
          })
        }
        return realDecrypt(algo, key, data)
      })
    const waitFor = async (cond: () => boolean) => {
      for (let i = 0; i < 100; i += 1) {
        if (cond()) return
        await new Promise((r) => setTimeout(r, 1))
      }
    }
    try {
      const active = Array.from({ length: 16 }, () => store.decrypt(3, encA, 'msg'))
      await waitFor(() => releases.length === 16)
      expect(releases.length).toBe(16)

      const order: string[] = []
      const history = store.decrypt(3, encB, 'msg', { priority: 'history' }).then((v) => {
        order.push('history')
        return v
      })
      const aborted = new AbortController()
      const queuedAbort = store.decrypt(3, encC, 'msg', {
        priority: 'history',
        signal: aborted.signal,
      })
      aborted.abort()
      await expect(queuedAbort).resolves.toBeNull()
      const realtime = store.decrypt(3, encD, 'msg').then((v) => {
        order.push('realtime')
        return v
      })

      // 释放一个槽位：应优先启动 realtime，history 继续排队
      releases.shift()!()
      await waitFor(() => order.length === 1)
      expect(order[0]).toBe('realtime')

      while (releases.length) releases.shift()!()
      await Promise.all([...active, history, realtime])
      expect(order).toEqual(['realtime', 'history'])
    } finally {
      spy.mockRestore()
    }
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

  it('enc2 按 keyId 选择历史版本并支持手动轮换后重取密钥', async () => {
    const oldCk = crypto.getRandomValues(new Uint8Array(32))
    const newCk = crypto.getRandomValues(new Uint8Array(32))
    const rotateCk = crypto.getRandomValues(new Uint8Array(32))
    mocks.getConvKey.mockResolvedValue({
      enabled: true,
      found: false,
      key: bytesToBase64Url(newCk),
      keyId: 2,
      keys: [
        { keyId: 1, key: bytesToBase64Url(oldCk) },
        { keyId: 2, key: bytesToBase64Url(newCk) },
      ],
    })
    const store = useE2EEStore()
    await store.refreshEnabled(3)

    // 历史 enc1 用旧版本 CK 加密、enc2 用新版本 keyId=2 加密，都能解密
    const oldEnc = await encryptContent('old v1', oldCk, 3, 'msg')
    const newEnc = await store.encrypt(3, 'new v2', 'msg')
    expect(newEnc!.startsWith('enc2.')).toBe(true)
    expect(await store.decrypt(3, oldEnc, 'msg')).toBe('old v1')
    expect(await store.decrypt(3, newEnc!, 'msg')).toBe('new v2')

    // 手动轮换：服务端返回 keyId=3，随后重取 keys 列表
    mocks.rotateConvKey.mockResolvedValue({ ok: true, keyId: 3 })
    mocks.getConvKey.mockResolvedValue({
      enabled: true,
      found: false,
      key: bytesToBase64Url(rotateCk),
      keyId: 3,
      keys: [
        { keyId: 1, key: bytesToBase64Url(oldCk) },
        { keyId: 2, key: bytesToBase64Url(newCk) },
        { keyId: 3, key: bytesToBase64Url(rotateCk) },
      ],
    })
    await expect(store.rotateKey(3)).resolves.toBe(3)
    const rotatedEnc = await store.encrypt(3, 'rotated', 'msg')
    expect(rotatedEnc!.startsWith('enc2.')).toBe(true)
    expect(await store.decrypt(3, rotatedEnc!, 'msg')).toBe('rotated')
    expect(await store.decrypt(3, oldEnc, 'msg')).toBe('old v1')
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

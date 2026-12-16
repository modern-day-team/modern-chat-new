// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mocks = vi.hoisted(() => ({
  getConvKey: vi.fn(),
}))

vi.mock('@/core/network/endpoints', () => ({
  e2eeApi: { getConvKey: mocks.getConvKey },
  convApi: { members: vi.fn() },
}))

import { useE2EEStore } from './e2ee'

describe('E2EE 取钥并发合并', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    mocks.getConvKey.mockReset()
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
})

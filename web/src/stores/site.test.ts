// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

import type { SiteConfig } from '@/core/network/endpoints'

const mocks = vi.hoisted(() => ({ get: vi.fn() }))

vi.mock('@/core/network/endpoints', () => ({
  siteApi: {
    get: mocks.get,
    // 测试关注「值变化是否替换 config」；ETag/304 分支由服务端与 http 层测试覆盖，
    // 这里统一当作「未命中缓存」返回完整配置。
    getWithEtag: async () => ({ notModified: false, config: await mocks.get(), etag: '"test"' }),
  },
}))

import { useSiteStore } from './site'

/** 与服务端同形的一份配置；每次调用都返回新的 call 对象，模拟真实响应 */
function cfg(over: Partial<SiteConfig> = {}): SiteConfig {
  return {
    name: 'ModernChat',
    allowRegister: false,
    maintenanceMode: false,
    maintenanceMessage: '站点正在维护，请稍后再试。',
    requireInviteCode: false,
    requireEmail: false,
    requireEmailVerify: false,
    maxMessageLength: 1000,
    recallMinutes: 2,
    maxGroupMembers: 200,
    maxImageMB: 8,
    maxAudioMB: 5,
    maxFileMB: 20,
    maxVideoMB: 30,
    call: { enabled: false },
    ...over,
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  mocks.get.mockReset()
})

describe('useSiteStore.refresh', () => {
  it('字段未变化（call 是新对象）时不替换 config，避免轮询触发整屏重渲', async () => {
    const store = useSiteStore()
    mocks.get.mockResolvedValueOnce(cfg({ name: 'Alpha' }))
    await store.refresh()
    const first = store.config
    expect(first.name).toBe('Alpha')

    mocks.get.mockResolvedValueOnce(cfg({ name: 'Alpha' }))
    await store.refresh()
    expect(store.config).toBe(first)
  })

  it('call.enabled 变化时替换 config', async () => {
    const store = useSiteStore()
    mocks.get.mockResolvedValueOnce(cfg({ name: 'Alpha' }))
    await store.refresh()
    const first = store.config

    mocks.get.mockResolvedValueOnce(cfg({ name: 'Alpha', call: { enabled: true } }))
    await store.refresh()
    expect(store.config).not.toBe(first)
    expect(store.config.call.enabled).toBe(true)
  })

  it('普通标量字段变化时替换 config', async () => {
    const store = useSiteStore()
    mocks.get.mockResolvedValueOnce(cfg({ name: 'Alpha' }))
    await store.refresh()
    const first = store.config

    mocks.get.mockResolvedValueOnce(cfg({ name: 'Beta' }))
    await store.refresh()
    expect(store.config).not.toBe(first)
    expect(store.config.name).toBe('Beta')
  })
})
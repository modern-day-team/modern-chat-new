import { beforeEach, describe, expect, it, vi } from 'vitest'

// 网络层用 mock 顶替：本用例只断言「路径与查询参数怎么拼」，不关心传输实现。
vi.mock('@/core/network/http', () => ({
  ApiError: class extends Error {},
  http: {
    get: vi.fn(),
    post: vi.fn(),
    put: vi.fn(),
    patch: vi.fn(),
    delete: vi.fn(),
    upload: vi.fn(),
    getAbortable: vi.fn(),
  },
  rawFetch: vi.fn(),
}))

import { http } from '@/core/network/http'
import { adminApi } from './admin'
import { authApi } from './auth'
import { convApi, pushApi, stickerApi } from './chat'
import { pluginApi, pluginDataApi } from './plugin'
import { userApi } from './user'

const del = vi.mocked(http.delete)
const get = vi.mocked(http.get)

beforeEach(() => {
  vi.clearAllMocks()
})

/**
 * 路径与查询参数的契约。
 *
 * 重构把 `delete` 的模板串改成 `pathOf()` 构造、把查询串改成参数对象，
 * 这里断言拼出来的路径与改造前逐字一致（含 id 编码），避免「看起来等价」
 * 却把 `/files/1/2` 之类的路径拼错。
 */
describe('endpoints 路径拼装', () => {
  it('delete 类接口按 id 定位并对特殊字符编码', () => {
    stickerApi.remove(7)
    expect(del).toHaveBeenLastCalledWith('/stickers/7')

    convApi.removeFile(7)
    expect(del).toHaveBeenLastCalledWith('/files/7')

    convApi.remove(7)
    expect(del).toHaveBeenLastCalledWith('/conversations/7')

    convApi.deleteMessage(7, 9)
    expect(del).toHaveBeenLastCalledWith('/conversations/7/messages/9')

    userApi.unblock(7)
    expect(del).toHaveBeenLastCalledWith('/users/7/block')

    authApi.revokeSession(7)
    expect(del).toHaveBeenLastCalledWith('/me/sessions/7')
  })

  it('id 里的 / 与 ? 会被编码成单个路径段', () => {
    // 后端 id 是数字，但插件 id / 会话 id 在类型上可能来自字符串，编码必须兜住
    ;(pluginApi.remove as unknown as (id: string) => unknown)('a/b?c')
    expect(del).toHaveBeenLastCalledWith('/plugins/a%2Fb%3Fc')
  })

  it('查询参数走参数对象，空值不下发', () => {
    adminApi.updateLog(0, 30)
    expect(get).toHaveBeenLastCalledWith('/admin/update/log', { before: 0, limit: 30 })

    adminApi.updateJobs()
    expect(get).toHaveBeenLastCalledWith('/admin/update/jobs', { limit: 20 })

    adminApi.updateCheck()
    expect(get).toHaveBeenLastCalledWith('/admin/update/check', undefined)

    adminApi.updateCheck('stable')
    expect(get).toHaveBeenLastCalledWith('/admin/update/check', { channel: 'stable' })
  })

  it('带路径段又带查询参数的接口两段都要对', () => {
    adminApi.updateJobLog('job-1', 5, 10)
    expect(get).toHaveBeenLastCalledWith('/admin/update/jobs/job-1/log', { before: 5, limit: 10 })
  })

  it('通话轮询接口带缓存破坏参数（绕开 CDN 缓存的旧响应 / 旧 301）', () => {
    adminApi.callConnections()
    expect(get).toHaveBeenLastCalledWith('/admin/call/connections', { _: expect.any(Number) })

    adminApi.callStats()
    expect(get).toHaveBeenLastCalledWith('/admin/call/stats', { _: expect.any(Number) })
  })

  it('已编码的查询值不走参数对象（避免 + 与空格的编码语义变化）', () => {
    pluginDataApi.remove(3, 'a b+c')
    expect(del).toHaveBeenLastCalledWith('/plugins/3/data?key=a%20b%2Bc')

    pushApi.unsubscribe('https://fcm.example/x?y=1')
    expect(del).toHaveBeenLastCalledWith(
      '/push/subscribe?endpoint=https%3A%2F%2Ffcm.example%2Fx%3Fy%3D1',
    )
  })
})
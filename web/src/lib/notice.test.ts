import { afterEach, describe, expect, it, vi } from 'vitest'
import { notice, setNoticeHandler } from './notice'

afterEach(() => {
  setNoticeHandler(null)
})

describe('notice 窄接口', () => {
  it('未注册处理器时静默忽略，不抛错', () => {
    expect(() => {
      notice.info('a')
      notice.success('b')
      notice.warning('c')
      notice.error('d')
    }).not.toThrow()
  })

  it('注册处理器后按级别转发文本与带时长对象', () => {
    const handler = vi.fn()
    setNoticeHandler(handler)

    notice.error('发送失败')
    notice.info({ content: '服务器即将重启', duration: 8000 })

    expect(handler).toHaveBeenNthCalledWith(1, 'error', '发送失败')
    expect(handler).toHaveBeenNthCalledWith(2, 'info', { content: '服务器即将重启', duration: 8000 })
  })

  it('传入 null 可复位处理器', () => {
    const handler = vi.fn()
    setNoticeHandler(handler)
    setNoticeHandler(null)
    notice.warning('复位后不再转发')
    expect(handler).not.toHaveBeenCalled()
  })
})

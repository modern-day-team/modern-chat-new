// @vitest-environment happy-dom
import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * feedback.ts 是模块级单例，每个用例通过 resetModules 拿到干净状态。
 * 这里只验证「handle → 自己那个弹窗」的绑定，不依赖 DOM 渲染。
 */
let fb: typeof import('./feedback')

beforeEach(async () => {
  vi.resetModules()
  fb = await import('./feedback')
})

describe('DialogPlugin handle', () => {
  it('旧 handle 迟到的 destroy 不会误关已排在后面、正在显示的新弹窗', () => {
    const first = fb.DialogPlugin.confirm({ header: 'A' })
    const second = fb.DialogPlugin.confirm({ header: 'B' })

    // 队列里 A 正在显示；ESC 关掉 A 后 B 顶上
    fb.dialogInternals.onDismiss()
    expect(fb.mcDialog.header).toBe('B')
    expect(fb.mcDialog.visible).toBe(true)

    // A 的异步 onConfirm 结束才调用它的 destroy：此时不能关掉 B
    first.destroy()
    expect(fb.mcDialog.header).toBe('B')
    expect(fb.mcDialog.visible).toBe(true)

    second.destroy()
    expect(fb.mcDialog.visible).toBe(false)
  })

  it('正常确认后 destroy 关闭自己的弹窗', () => {
    const handle = fb.DialogPlugin.confirm({ header: 'A' })
    fb.dialogInternals.onConfirmClick()
    handle.destroy()
    expect(fb.mcDialog.visible).toBe(false)
  })

  it('alert 不渲染取消按钮', () => {
    fb.DialogPlugin.alert({ header: 'A' })
    expect(fb.mcDialog.cancelText).toBe('')
  })
})
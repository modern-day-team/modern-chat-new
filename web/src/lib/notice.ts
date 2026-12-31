/**
 * 全局轻提示（toast）的窄接口 —— 依赖倒置，供 stores / composables 使用。
 *
 * 状态层与组合层不应反向依赖 UI 层（components/ui/feedback）。这里只定义
 * 「提示什么」与一句句柄，真正的渲染队列由应用入口 main.ts 调用
 * setNoticeHandler() 注册（MessagePlugin）。未注册时静默忽略（单测默认无 UI）。
 */
export type NoticeKind = 'info' | 'success' | 'warning' | 'error'

export type NoticeInput = string | { content: string; duration?: number }

type NoticeHandler = (kind: NoticeKind, input: NoticeInput) => void

let handler: NoticeHandler | null = null

/** 注册 / 清空真实的提示实现（main.ts 启动时注入；传入 null 供测试复位）。 */
export function setNoticeHandler(fn: NoticeHandler | null): void {
  handler = fn
}

function emit(kind: NoticeKind, input: NoticeInput): void {
  handler?.(kind, input)
}

export const notice = {
  info: (text: NoticeInput) => emit('info', text),
  success: (text: NoticeInput) => emit('success', text),
  warning: (text: NoticeInput) => emit('warning', text),
  error: (text: NoticeInput) => emit('error', text),
}

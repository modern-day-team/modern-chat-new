/**
 * 输入区状态：草稿（去抖）、引用目标、待跳转消息、正在编辑的消息。
 *
 * 从 conversations.ts 抽出的原因：这几组状态和消息收发状态机没有任何耦合，
 * 却因为「都属于聊天界面」被塞在同一个 2000+ 行的 setup store 里。
 * 现在由主 store 调用 createDrafts() 组装，对外键名保持不变。
 */
import { reactive, ref } from 'vue'

import type { Message } from '@/types/proto'

export function createDrafts() {
  /**
   * 各会话的未发送草稿。
   * 切换会话时 MessagePane 会随 :key 重建，输入框组件被销毁；
   * 若不把内容提到 store，用户打了一半的话会静默丢失。
   */
  const drafts = reactive<Record<number, string>>({})

  /**
   * 草稿写入去抖：打字是最热的前端事件，每个按键都写响应式 drafts，
   * 侧栏每一行都读 draftOf（「有草稿」指示），等于按打字频率整表重渲。
   * 写入先落 pending，300ms 后才进响应式 drafts；读取走 draftOf（保持纯读，
   * 切会话时由输入框组件在卸载前调 flushDraft 落定，保证不丢字）。
   */
  const draftTimers = new Map<number, ReturnType<typeof setTimeout>>()
  const pendingDrafts = new Map<number, string>()
  const DRAFT_DEBOUNCE_MS = 300
  /** 外部（插件）写入草稿后 bump，输入框据此同步内容；普通打字不触发避免回环 */
  const draftRevision = ref(0)

  /** 记录/清除草稿（空串即清除）。打字路径用，写入去抖 */
  function setDraft(convId: number, text: string) {
    pendingDrafts.set(convId, text)
    const t = draftTimers.get(convId)
    if (t) clearTimeout(t)
    draftTimers.set(
      convId,
      setTimeout(() => flushDraft(convId), DRAFT_DEBOUNCE_MS),
    )
  }

  /** 立即落定某会话的未决草稿（空串即清除）。切换会话/发送前调用 */
  function flushDraft(convId: number | null | undefined) {
    if (!convId) return
    const t = draftTimers.get(convId)
    if (t) {
      clearTimeout(t)
      draftTimers.delete(convId)
    }
    const text = pendingDrafts.get(convId)
    if (text === undefined) return
    pendingDrafts.delete(convId)
    if (text) drafts[convId] = text
    else delete drafts[convId]
  }

  /** 插件等外部来源写草稿：立即落定并通知输入区，空串即清除 */
  function setExternalDraft(convId: number, text: string) {
    setDraft(convId, text)
    flushDraft(convId)
    draftRevision.value += 1
  }

  /** 读回草稿 */
  function draftOf(convId: number): string {
    return drafts[convId] ?? ''
  }

  /**
   * 待引用的消息。
   * 放在 store 而不是 MessagePane 本地：输入区（Composer）是同级组件，
   * 右键「引用」要跨组件传，走 store 比一路 emit 干净。
   */
  const replyTarget = ref<Message | null>(null)
  /** 搜索结果待定位的消息 id；MessagePane 渲染到该条后会自动滚动并高亮 */
  const pendingJumpId = ref<number | null>(null)
  /** 正在编辑的消息；输入区据此切换为「编辑模式」 */
  const editingMessage = ref<Message | null>(null)

  function setEditingMessage(m: Message | null) {
    editingMessage.value = m
  }

  function setReplyTarget(m: Message | null) {
    replyTarget.value = m
  }

  /** 清空全部未决定时器（登出/被踢）；草稿内容由调用方另行清空。 */
  function resetDrafts() {
    for (const t of draftTimers.values()) clearTimeout(t)
    draftTimers.clear()
    pendingDrafts.clear()
  }

  return {
    drafts,
    draftRevision,
    setDraft,
    flushDraft,
    setExternalDraft,
    draftOf,
    resetDrafts,
    replyTarget,
    pendingJumpId,
    editingMessage,
    setEditingMessage,
    setReplyTarget,
  }
}

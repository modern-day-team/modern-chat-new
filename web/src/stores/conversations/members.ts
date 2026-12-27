/**
 * 会话成员缓存：@ 选人列表与引用摘要里的昵称。
 *
 * 从 conversations.ts 抽出：成员缓存只依赖 convApi，与消息状态机无关，
 * 但之前和收发件逻辑共享同一个闭包。由主 store 调 createMembers() 组装。
 */
import { reactive, ref } from 'vue'

import { convApi } from '@/core/network/endpoints'
import type { ConversationMember } from '@/types/proto'

export function createMembers() {
  const membersByConv = reactive<Record<number, ConversationMember[]>>({})
  const membersLoading = reactive<Record<number, boolean>>({})
  /**
   * 会话元信息变更计数（成员/群名/公告）。
   * 详情面板与输入区用它触发重拉——它们不是 WS 帧的直接接收方，
   * 靠这个计数感知「当前会话变了」。
   */
  const convChangeTick = ref(0)

  async function loadMembers(convId: number, force = false): Promise<ConversationMember[]> {
    if (!force && membersByConv[convId]) return membersByConv[convId]
    if (membersLoading[convId]) return membersByConv[convId] ?? []
    membersLoading[convId] = true
    try {
      const list = await convApi.members(convId)
      membersByConv[convId] = Array.isArray(list) ? list : []
      return membersByConv[convId]
    } catch {
      return membersByConv[convId] ?? []
    } finally {
      membersLoading[convId] = false
    }
  }

  /** 按 userId 取昵称；未加载时返回空串（调用方自行兜底） */
  function memberNickname(convId: number, userId: number): string {
    return membersByConv[convId]?.find((m) => m.user.id === userId)?.user.nickname ?? ''
  }

  return { membersByConv, membersLoading, convChangeTick, loadMembers, memberNickname }
}

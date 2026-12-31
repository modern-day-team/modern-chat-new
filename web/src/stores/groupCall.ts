import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

/**
 * 群聊语音通话的全局状态（供群聊消息顶部横幅 / 邀请弹窗读取）。
 *
 * 群通话浮层（GroupCallOverlay）挂在 ChatLayout 上，而顶部提示条在
 * MessagePane 头部——两者隔了多层组件。这里用共享 store 暴露当前群通话
 * 的会话、成员数，以及待处理的邀请，避免逐层透传 props。
 */
export interface GroupCallInvite {
  callId: string
  convId: number
  convName: string
  inviterId: number
  inviterName: string
}

export const useGroupCallStore = defineStore('groupCall', () => {
  /** 本端是否在群通话中 */
  const active = ref(false)
  /** 本端所在群通话的会话 id（0 表示未在通话） */
  const activeConvId = ref(0)
  /** 本端所在群通话的成员数（含自己） */
  const activeMemberCount = ref(0)
  /** 待处理的群通话邀请（最新一条） */
  const pendingInvite = ref<GroupCallInvite | null>(null)

  /** 当前会话是否正在群通话中（用于消息区顶部横幅）。 */
  function isActiveIn(convId: number): boolean {
    return active.value && activeConvId.value === convId
  }

  /** 当前会话正在群通话中的成员数。 */
  const activeIn = (convId: number) =>
    computed(() => (active.value && activeConvId.value === convId ? activeMemberCount.value : 0))

  function setActive(convId: number, memberCount: number) {
    active.value = true
    activeConvId.value = convId
    activeMemberCount.value = memberCount
  }

  function clearActive() {
    active.value = false
    activeConvId.value = 0
    activeMemberCount.value = 0
  }

  function setInvite(invite: GroupCallInvite) {
    pendingInvite.value = invite
  }

  function clearInvite() {
    pendingInvite.value = null
  }

  return {
    active,
    activeConvId,
    activeMemberCount,
    pendingInvite,
    isActiveIn,
    activeIn,
    setActive,
    clearActive,
    setInvite,
    clearInvite,
  }
})

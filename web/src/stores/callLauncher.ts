import { defineStore } from 'pinia'

import type { MediaType } from '@/components/call/logic'

/**
 * 通话发起入口的共享注册表。
 *
 * 通话浮层（CallOverlay）挂在 ChatLayout 上，而「点击通话记录再次发起」的入口
 * 在 MessageRow 里——两者隔了 MessagePane 好几层。逐层透传一个 prop 会让所有
 * 中间组件都多一个与自身无关的参数，这里改成 ChatLayout 挂载时注册实现、
 * 行组件按需调用。
 *
 * 未注册时（如详情面板独立渲染行组件）start 是 no-op，调用方不需要判空。
 */
export const useCallLauncherStore = defineStore('callLauncher', () => {
  let impl: ((peerId: number, mediaType: MediaType, convId: number) => void) | null = null

  /** 由 ChatLayout 在挂载时注册（卸载时传 null 注销）。 */
  function register(fn: ((peerId: number, mediaType: MediaType, convId: number) => void) | null) {
    impl = fn
  }

  /** 是否可发起通话（站点已开启通话且语音服务器已就绪时有实现）。 */
  function available(): boolean {
    return impl !== null
  }

  /** 发起通话；未注册或参数非法时静默忽略。 */
  function start(peerId: number, mediaType: MediaType, convId = 0) {
    if (!impl || peerId <= 0) return
    impl(peerId, mediaType, convId)
  }

  return { register, available, start }
})
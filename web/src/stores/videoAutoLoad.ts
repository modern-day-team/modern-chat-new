import { ref } from 'vue'
import { defineStore } from 'pinia'
import type { Message } from '@/types/proto'

/**
 * 本端发送时已确认的上传字节数；仅在本页保留，不作为新的服务端消息字段。
 * 只认当前用户自己发送的消息，绝不信任对端可复用的 clientMsgId。
 */
export const useVideoAutoLoadStore = defineStore('video-auto-load', () => {
  const sizes = ref(new Map<string, number>())
  const ownKey = (clientMsgId: string) => `own:${clientMsgId}`

  function sizeFor(message: Pick<Message, 'senderId' | 'clientMsgId'>, viewerId: number | undefined): number | undefined {
    if (!viewerId || message.senderId !== viewerId || !message.clientMsgId) return undefined
    return sizes.value.get(ownKey(message.clientMsgId))
  }

  function recordOwn(clientMsgId: string | undefined, size: number) {
    if (!clientMsgId || !Number.isFinite(size) || size <= 0) return
    sizes.value.set(ownKey(clientMsgId), size)
  }

  return { sizes, sizeFor, recordOwn }
})

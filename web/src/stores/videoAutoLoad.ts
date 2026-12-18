import { ref } from 'vue'
import { defineStore } from 'pinia'

/** 已确认上传字节数的消息；仅在本页保留，不作为新的服务端消息字段。 */
export const useVideoAutoLoadStore = defineStore('video-auto-load', () => {
  const sizes = ref(new Map<string, number>())

  function sizeFor(messageId: number, clientMsgId?: string): number | undefined {
    return clientMsgId ? sizes.value.get(clientMsgId) : sizes.value.get(String(messageId))
  }

  function record(messageId: number, clientMsgId: string | undefined, size: number, confirmed = false) {
    if (!Number.isFinite(size) || size <= 0) return
    const existing = sizeFor(messageId, clientMsgId)
    if (!confirmed && existing != null) return
    if (clientMsgId) sizes.value.set(clientMsgId, size)
    // 乐观消息获服务端 id 后仍可按新 id 查到，不依赖本地上传缓存是否被清理。
    if (messageId > 0) sizes.value.set(String(messageId), size)
  }

  return { sizes, sizeFor, record }
})

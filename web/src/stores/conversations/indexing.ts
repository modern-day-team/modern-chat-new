/**
 * 消息与会话索引 + 本地缓存持久化。
 *
 * 为什么单独成模块：conversations.ts 里每一次 WS 帧都要走这几张热路径索引，
 * 但它们只依赖「数据在哪」而不依赖收发状态机。抽出来后主 store 只负责编排，
 * 索引的写入点也集中在一个文件里，便于核对「谁在维护索引」。
 *
 * 状态由主 store 创建后注入（响应式对象只能有一个来源），这里只提供维护函数。
 */
import { reactive, ref, type Ref, type ShallowRef } from 'vue'

import type { Conversation, Message } from '@/types/proto'

import { reorderConversationList, sortSidebarConversations } from '../conversationOrder'
import { createMessageCacheQueue } from '../messageCacheQueue'
import { saveCachedMessages } from '../messageCache'

export interface IndexingContext {
  conversations: Ref<Conversation[]>
  orderedConversations: ShallowRef<Conversation[]>
  messagesByConv: Record<number, Message[]>
  historyPagesByConv: Record<number, number>
  hasMoreByConv: Record<number, boolean>
  loadedFirstPageByConv: Record<number, boolean>
  /** IndexedDB 缓存的命名空间，按登录用户隔离。 */
  cacheScope: () => string
}

export function createIndexing(ctx: IndexingContext) {
  // messagesByConv / conversations 的伴随索引：每帧 WS 消息的热路径此前要做
  // 多次全表线性扫（去重、回显定位、已读游标、撤回/表情/送达定位），群突发时
  // 成本 O(5n)。索引在唯一的几个写入口同步维护；存的是 reactive 数组里的
  // 代理对象，帧处理器经索引拿到引用后原地修改，视图照常响应。
  const msgIdx = new Map<number, Map<number, Message>>() // convId -> (id -> msg)
  const msgByClient = new Map<string, Message>() // clientMsgId -> msg（全局唯一）
  const maxIdByConv = new Map<number, number>() // convId -> 最大已落库消息 id
  const convIdx = new Map<number, Conversation>() // convId -> conv
  /** 会话列表结构变化计数（整表拉取/增删/替换）：convById 的读取方据此重算 */
  const convListTick = ref(0)

  function rebuildMsgIndex(convId: number) {
    const list = ctx.messagesByConv[convId]
    let idx = msgIdx.get(convId)
    if (!idx) {
      idx = new Map<number, Message>()
      msgIdx.set(convId, idx)
    }
    idx.clear()
    let max = 0
    for (const [k, v] of msgByClient) if (v.conversationId === convId) msgByClient.delete(k)
    for (const m of list ?? []) {
      idx.set(m.id, m)
      if (m.id > max) max = m.id
      if (m.clientMsgId) msgByClient.set(m.clientMsgId, m)
    }
    maxIdByConv.set(convId, max)
  }

  // 消息本地缓存（IndexedDB）：落库/解密后防抖写入，刷新后直接读本地，不再重复向服务器拉取与解密
  const messageCacheQueue = createMessageCacheQueue({
    currentScope: ctx.cacheScope,
    write: (scope, id) => {
      if (!ctx.loadedFirstPageByConv[id]) return
      const list = ctx.messagesByConv[id] ?? []
      const cacheable = list
        .filter((m) => !m.pending && !(m.decrypting && !m.cipherContent))
        .map((m) =>
          m.decrypting && m.cipherContent
            ? { ...m, content: m.cipherContent, decrypting: false }
            : m,
        )
      void saveCachedMessages(scope, id, cacheable, !!ctx.hasMoreByConv[id])
    },
  })

  function schedulePersistMessages(convId: number) {
    messageCacheQueue.schedule(convId)
  }

  function indexMsg(convId: number, m: Message | undefined) {
    if (!m) return
    // 索引里只存响应式代理：服务端分页 / 本地缓存合并进来的消息对象是普通对象，
    // 异步解密回填时若直接改普通对象（msg.content = 明文），Vue 收不到 set 触发，
    // 消息气泡会永远停在「正在解密…」——必须让索引与列表共享同一个 proxy。
    const rm = reactive(m) as Message
    let idx = msgIdx.get(convId)
    if (!idx) {
      idx = new Map<number, Message>()
      msgIdx.set(convId, idx)
    }
    idx.set(rm.id, rm)
    if (rm.clientMsgId) msgByClient.set(rm.clientMsgId, rm)
    if (rm.id > (maxIdByConv.get(convId) ?? 0)) maxIdByConv.set(convId, rm.id)
    schedulePersistMessages(convId)
  }

  function unindexMsg(m: Message | undefined) {
    if (!m) return
    msgIdx.get(m.conversationId)?.delete(m.id)
    if (m.clientMsgId && msgByClient.get(m.clientMsgId) === m) msgByClient.delete(m.clientMsgId)
  }

  /** 会话消息缓存整体丢弃（移除会话/登出） */
  function dropMsgIndex(convId: number) {
    msgIdx.delete(convId)
    maxIdByConv.delete(convId)
    delete ctx.historyPagesByConv[convId]
    for (const [k, v] of msgByClient) if (v.conversationId === convId) msgByClient.delete(k)
  }

  function rebuildConvIndex() {
    convIdx.clear()
    for (const c of ctx.conversations.value) convIdx.set(c.id, c)
    convListTick.value++
  }

  /** 会话定位（热路径替代 conversations.find）：列表结构变化时读取方经 convListTick 重算 */
  function convById(convId: number | null | undefined): Conversation | undefined {
    void convListTick.value
    if (convId == null) return undefined
    return convIdx.get(convId)
  }

  function rebuildConversationOrder() {
    ctx.orderedConversations.value = sortSidebarConversations(ctx.conversations.value)
  }

  /**
   * 单个会话的最后消息/置顶状态变化后，只移动这一项。
   * 侧栏不再在 computed 里对整表排序；调用点都是本 store 的写入口，
   * 避免每个 WS 帧重新扫描/排序 500 个会话。
   */
  function reorderConversation(convId: number) {
    const conv = convById(convId)
    if (!conv) return
    // 顺序没变时返回 null：不复制数组、不触发侧栏整表 diff。
    // 活跃会话通常已在顶部，绝大多数消息帧都属于这种情况。
    const next = reorderConversationList(ctx.orderedConversations.value, conv)
    if (!next) return
    ctx.orderedConversations.value = next
  }

  /** 消息定位（热路径替代 list.find(m => m.id === ...)） */
  function msgById(convId: number, id: number): Message | undefined {
    return msgIdx.get(convId)?.get(id)
  }

  return {
    msgIdx,
    msgByClient,
    maxIdByConv,
    convIdx,
    convListTick,
    messageCacheQueue,
    rebuildMsgIndex,
    schedulePersistMessages,
    indexMsg,
    unindexMsg,
    dropMsgIndex,
    rebuildConvIndex,
    convById,
    rebuildConversationOrder,
    reorderConversation,
    msgById,
  }
}

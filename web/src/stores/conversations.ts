import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { defineStore } from 'pinia'

import { convApi, agentApi, type MessagesPage } from '@/core/network/endpoints'
import { uuid } from '@/core/network/uuid'
import type {
  AgentApprovalState,
  AgentRun,
  Conversation,
  ConversationMember,
  Message,
  ReplyBrief,
  SearchHit,
} from '@/types/proto'
import { MessagePlugin } from '@/components/ui/feedback'
import { useAuthStore } from './auth'
import { useAgentsStore } from './agents'
import { useBadgeStore } from './badge'
import { extractUploadRefs, useE2EEStore } from './e2ee'
import { isEncrypted as isCipher } from '@/core/message/envelope'
import {
  decodeAgentEnvelope,
  encodeAgentEnvelope,
  type AgentEnvelope,
} from '@/core/message/agentEnvelope'
// 可选层加载器：端侧 Agent 实现只在用户真的触发提问时下载（含浏览器 AI 探测与回退
// 逻辑），不进入主包。见 docs/frontend/前端技术方案.md「内核 / 可选层分层」。
let onDeviceAgentPromise: Promise<typeof import('@/optional/agent/ondevice/agent')> | null = null
function loadOnDeviceAgent() {
  return (onDeviceAgentPromise ??= import('@/optional/agent/ondevice/agent'))
}
import {
  detectMentionIds,
  isMediaMsgType,
  recallNoticeVisible,
} from '@/components/chat/messageRules'
import { reorderConversationList, sortSidebarConversations } from './conversationOrder'
import { useSiteStore } from './site'
import {
  clearMessageCache,
  loadAllCachedMessages,
  loadCachedMessages,
  saveCachedMessages,
} from './messageCache'
import { createMessageCacheQueue } from './messageCacheQueue'
import { mergeServerMessages } from './messageMerge'
import { contentMatches, searchableMessage } from './localSearch'
import type { ClientFrame, ServerFrame } from '@/types/proto'

// 乐观消息本地 id：同毫秒连发时 -Date.now() 会碰撞并污染 msgIdx。
// 时间戳放大 1000 倍再叠加进程内自增序号，既保持负数语义又保证短时间唯一。
let localIdSeq = 0
function nextLocalMessageId(): number {
  localIdSeq += 1
  return -(Date.now() * 1000 + (localIdSeq % 1000))
}

/**
 * 断线后是否需要按服务端权威信号补齐积压。
 *
 * 只信 unreadCount + lastReadMessageId。绝不能再用「本地相邻消息 id 的差值」
 * 推断缺口：messages.id 是全局自增主键，其他会话交错写入同样会撑出大间隔，
 * 把它当缺口会在每次重连时反复空扫、重复拉同一批消息。真正的会话内缺口
 * 由 Sync v2 的服务端会话级 seq 解决；在此之前，中间断档由用户上翻历史自然补齐。
 */
export function needsBackfill(
  conv: Pick<Conversation, 'unreadCount' | 'lastReadMessageId'> | undefined,
): boolean {
  return !!conv && conv.unreadCount > 0 && (conv.lastReadMessageId ?? 0) > 0
}

/**
 * 断线补齐最多取 10 页（约 1000 条），但先只收集、不碰 store。
 * 原实现每页都 mergeServerPage：排序、索引重建与 Vue 更新各做 10 次；
 * 网络串行无法避免，本地合并必须收敛成一次。
 */
export async function collectBackfillMessages(
  afterId: number,
  topLoaded: number,
  fetchPage: (after: number) => Promise<MessagesPage>,
): Promise<{ messages: Message[]; afterId: number }> {
  let after = afterId
  const messages: Message[] = []
  for (let page = 0; page < 10; page++) {
    const result = await fetchPage(after)
    const incoming = result.messages ?? []
    if (!incoming.length) break
    messages.push(...incoming)
    const next = incoming[incoming.length - 1]?.id ?? after
    if (next <= after) break
    after = next
    // 已接上本地最新一条：再往上只会有 WS 帧增量，不在这里重复拉
    if (topLoaded > 0 && after >= topLoaded) break
    if (!result.hasMore) break
  }
  return { messages, afterId: after }
}

/** 会话列表 + 消息缓存 + 收发件状态机（§9.1 链路的前端侧） */
export const useConversationsStore = defineStore('conversations', () => {
  const auth = useAuthStore()

  const conversations = ref<Conversation[]>([])
  const orderedConversations = shallowRef<Conversation[]>([])
  const currentConvId = ref<number | null>(null)
  /**
   * 各会话的未发送草稿。
   * 切换会话时 MessagePane 会随 :key 重建，输入框组件被销毁；
   * 若不把内容提到 store，用户打了一半的话会静默丢失。
   */
  const drafts = reactive<Record<number, string>>({})
  const messagesByConv = reactive<Record<number, Message[]>>({})
  // 历史上翻页数上限：loadMore 是前置插入，不能复用 trimMessages（会裁掉刚加载的旧消息）。
  // 20 页 × 30 条 = 600 条历史，加上最近 800 条缓存，单会话内存有确定上界。
  const HISTORY_PAGE_CAP = 20
  const historyPagesByConv = reactive<Record<number, number>>({})

  // ===== 消息与会话索引 =====
  // messagesByConv / conversations 的伴随索引：每帧 WS 消息的热路径此前要做
  // 多次全表线性扫（去重、回显定位、已读游标、撤回/表情/送达定位），群突发时
  // 成本 O(5n)。索引在唯一的几个写入口同步维护；存的是 reactive 数组里的
  // 代理对象，帧处理器经索引拿到引用后原地修改，视图照常响应。
  const msgIdx = new Map<number, Map<number, Message>>() // convId -> (id -> msg)
  const msgByClient = new Map<string, Message>() // clientMsgId -> msg（全局唯一）
  // Agent 流式气泡：runId -> 临时消息（负 id，结束时换成服务端 messageId）。
  // agentStreamByClient 用 prompt 的 clientMsgId 关联，最终 message 帧到达时替换。
  const agentStreams = reactive<Record<number, Message>>({})
  const agentStreamByClient = new Map<string, number>()
  // approvalId -> 审批卡片状态；只由 agent_tool_call / agent_approval / 重放驱动。
  const agentApprovals = reactive<Record<number, AgentApprovalState>>({})
  /** 每个增量递增，MessagePane 据此在贴底时自动滚动（临时消息 id 不变） */
  const streamTick = ref(0)
  const maxIdByConv = new Map<number, number>() // convId -> 最大已落库消息 id
  const convIdx = new Map<number, Conversation>() // convId -> conv
  /** 会话列表结构变化计数（整表拉取/增删/替换）：convById 的读取方据此重算 */
  const convListTick = ref(0)

  // 浏览器标签页未读角标：写入轻量 badge store，App 入口不再依赖本模块。
  // 免打扰会话不计入；会话对象上的 unreadCount 是原地修改，watch 的 getter
  // 会跟踪到每个读数，列表整表替换同样会触发。
  const badge = useBadgeStore()
  watch(
    () => conversations.value.reduce((sum, c) => sum + (c.muted ? 0 : c.unreadCount), 0),
    (n) => badge.setUnreadTotal(n),
    { immediate: true },
  )

  function rebuildMsgIndex(convId: number) {
    const list = messagesByConv[convId]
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
  const DECRYPT_PENDING_TEXT = '正在解密…'

  function cacheScope(): string {
    return `u:${auth.user?.id ?? 0}`
  }

  const messageCacheQueue = createMessageCacheQueue({
    currentScope: cacheScope,
    write: (scope, id) => {
      if (!loadedFirstPageByConv[id]) return
      const list = messagesByConv[id] ?? []
      const cacheable = list
        .filter((m) => !m.pending && !(m.decrypting && !m.cipherContent))
        .map((m) =>
          m.decrypting && m.cipherContent
            ? { ...m, content: m.cipherContent, decrypting: false }
            : m,
        )
      void saveCachedMessages(scope, id, cacheable, !!hasMoreByConv[id])
    },
  })

  function schedulePersistMessages(convId: number) {
    messageCacheQueue.schedule(convId)
  }

  function indexMsg(convId: number, m: Message | undefined) {
    if (!m) return
    let idx = msgIdx.get(convId)
    if (!idx) {
      idx = new Map<number, Message>()
      msgIdx.set(convId, idx)
    }
    idx.set(m.id, m)
    if (m.clientMsgId) msgByClient.set(m.clientMsgId, m)
    if (m.id > (maxIdByConv.get(convId) ?? 0)) maxIdByConv.set(convId, m.id)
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
    delete historyPagesByConv[convId]
    for (const [k, v] of msgByClient) if (v.conversationId === convId) msgByClient.delete(k)
  }

  function rebuildConvIndex() {
    convIdx.clear()
    for (const c of conversations.value) convIdx.set(c.id, c)
    convListTick.value++
  }

  /** 会话定位（热路径替代 conversations.find）：列表结构变化时读取方经 convListTick 重算 */
  function convById(convId: number | null | undefined): Conversation | undefined {
    void convListTick.value
    if (convId == null) return undefined
    return convIdx.get(convId)
  }

  function rebuildConversationOrder() {
    orderedConversations.value = sortSidebarConversations(conversations.value)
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
    const next = reorderConversationList(orderedConversations.value, conv)
    if (!next) return
    orderedConversations.value = next
  }

  /** 消息定位（热路径替代 list.find(m => m.id === ...)） */
  function msgById(convId: number, id: number): Message | undefined {
    return msgIdx.get(convId)?.get(id)
  }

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

  // ===== 会话置顶 / 免打扰（服务端个人设置，跨设备一致）=====
  //
  // 之前置顶只存 localStorage：换设备就没了，而且和「免打扰」这类
  // 同类偏好分散在两处。现在统一走 user_conversations。

  /** 置顶会话 id（从服务端字段派生，列表排序用） */
  const pinnedIds = computed(() => conversations.value.filter((c) => c.pinned).map((c) => c.id))

  function isPinned(convId: number): boolean {
    return convById(convId)?.pinned === true
  }

  function isMuted(convId: number): boolean {
    return convById(convId)?.muted === true
  }

  /** 更新个人设置：只改传了的字段，返回服务端确认后的值 */
  async function setPrefs(
    convId: number,
    prefs: { pinned?: boolean; muted?: boolean; archived?: boolean },
  ) {
    const r = await convApi.setPrefs(convId, prefs)
    const c = convById(convId)
    if (c) {
      c.pinned = r.pinned
      c.muted = r.muted
      c.archived = r.archived
      reorderConversation(convId)
    }
  }

  function isArchived(convId: number): boolean {
    return convById(convId)?.archived === true
  }

  async function togglePin(convId: number) {
    await setPrefs(convId, { pinned: !isPinned(convId) })
  }

  async function toggleMute(convId: number) {
    await setPrefs(convId, { muted: !isMuted(convId) })
  }

  async function toggleArchive(convId: number) {
    await setPrefs(convId, { archived: !isArchived(convId) })
  }

  /** 删除会话：只从自己的列表移除，不退出群、不删除消息 */
  async function removeConversation(convId: number) {
    await convApi.remove(convId)
    conversations.value = conversations.value.filter((c) => c.id !== convId)
    rebuildConvIndex()
    rebuildConversationOrder()
    if (currentConvId.value === convId) currentConvId.value = null
    cancelPendingDecrypts(convId)
    delete messagesByConv[convId]
    dropMsgIndex(convId)
    delete hasMoreByConv[convId]
    delete loadedFirstPageByConv[convId]
    lastReportedReadByConv.delete(convId)
  }

  /** 清空聊天记录：消息本体保留，仅清除自己的本地与服务端可见历史 */
  async function clearConversation(convId: number) {
    const r = await convApi.clear(convId)
    messagesByConv[convId] = []
    rebuildMsgIndex(convId)
    hasMoreByConv[convId] = false
    loadedFirstPageByConv[convId] = true
    lastReportedReadByConv.delete(convId)
    const c = convById(convId)
    if (c) {
      c.unreadCount = 0
      c.mentionUnread = false
      c.lastMessageId = null
      c.lastMessageAt = null
      c.lastMessagePreview = null
      c.lastMessageType = null
      c.lastReadMessageId = r.clearedBeforeId
      reorderConversation(convId)
    }
    await loadConversations()
  }

  // ===== 会话成员缓存（@ 选人 / 引用摘要里的昵称）=====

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

  /** 读回草稿 */
  function draftOf(convId: number): string {
    return drafts[convId] ?? ''
  }
  const loadingMessages = ref(false)
  const hasMoreByConv = reactive<Record<number, boolean>>({})
  /**
   * 是否已真正拉取过首屏历史。
   * 不能再用 messagesByConv 是否存在来判断：会话在未打开时收到实时消息，
   * 也会为该会话建立数组，导致点开会话时跳过历史拉取、看起来「历史没了」。
   */
  const loadedFirstPageByConv = reactive<Record<number, boolean>>({})
  /** convId -> userId -> typing 过期时间戳 */
  const typingByConv = reactive<Record<number, Record<number, number>>>({})
  /** convId -> userId -> 已读到的消息 id */
  const readByConv = reactive<Record<number, Record<number, number>>>({})

  const currentConv = computed(() => convById(currentConvId.value) ?? null)
  const currentMessages = computed(() =>
    currentConvId.value === null ? [] : (messagesByConv[currentConvId.value] ?? []),
  )

  // ===== 会话列表 =====

  async function loadConversations() {
    // 接口异常时宁可显示空列表：直接赋值 {} 会让 sortedConvs 的 .filter/.sort 抛错
    const list = await convApi.list()
    conversations.value = Array.isArray(list) ? list : []
    rebuildConvIndex()
    rebuildConversationOrder()
    // 服务端若返回精简字段，保证本地状态字段完整
    for (const c of conversations.value) {
      if (hasMoreByConv[c.id] === undefined) hasMoreByConv[c.id] = true
    }
    // 当前会话已不在列表中（被踢 / 已退群）：清空选择，避免展示失效会话
    if (
      currentConvId.value !== null &&
      !conversations.value.some((c) => c.id === currentConvId.value)
    ) {
      currentConvId.value = null
    }
  }

  function upsertConversation(conv: Conversation) {
    const idx = conversations.value.findIndex((c) => c.id === conv.id)
    if (idx >= 0) conversations.value[idx] = { ...conversations.value[idx], ...conv }
    else conversations.value.push(conv)
    rebuildConvIndex()
    reorderConversation(conv.id)
  }

  /** 用户资料变更（昵称/头像）后就地更新会话 peer 与成员缓存，无需重新拉取 */
  function applyUserProfile(u: {
    userId: number
    nickname: string
    avatar: string
    avatarColor: string
  }) {
    for (const c of conversations.value) {
      if (c.peer?.id === u.userId) {
        c.peer = { ...c.peer, nickname: u.nickname, avatar: u.avatar, avatarColor: u.avatarColor }
      }
    }
    // 群聊不存 peer，昵称/头像由成员缓存提供：漏更新会让群成员列表、
    // 消息气泡的发送者名字与 @ 选择器一直显示旧资料，直到重进会话
    for (const list of Object.values(membersByConv)) {
      for (const m of list) {
        if (m.user.id === u.userId) {
          m.user = { ...m.user, nickname: u.nickname, avatar: u.avatar, avatarColor: u.avatarColor }
        }
      }
    }
  }

  // ===== 消息历史（游标分页 beforeId） =====

  async function openConversation(convId: number) {
    currentConvId.value = convId
    // 会话内 Agent 摘要与 E2EE 开关并行拉取，composer 的 Agent 选择器不必等消息
    void useAgentsStore().loadConvAgents(convId)
    // 同步本会话 E2EE 开关到 store，标题栏的加密状态按钮据此显示
    void useE2EEStore().refreshEnabled(convId)
    // 切到别的会话时退出编辑态，避免把 A 会话的编辑内容发到 B
    if (editingMessage.value && editingMessage.value.conversationId !== convId) {
      editingMessage.value = null
    }
    // 引用条同理：A 会话的引用残留到 B 会话，发送会被服务端以「引用的消息不存在」拒绝
    if (replyTarget.value && replyTarget.value.conversationId !== convId) {
      replyTarget.value = null
    }
    if (!loadedFirstPageByConv[convId]) {
      loadingMessages.value = true
      try {
        let cacheHit = false
        try {
          const cached = await loadCachedMessages(cacheScope(), convId)
          if (cached && cached.messages.length) {
            // 本地已缓存含明文的会话消息：直接渲染，不再向服务器拉第一页（刷新不再重复下载与解密）
            hasMoreByConv[convId] = cached.hasMore
            mergeServerPage(convId, cached.messages)
            loadedFirstPageByConv[convId] = true
            cacheHit = true
          }
        } catch {
          // 读缓存失败不影响主流程，回退到服务器拉取
        }
        if (!cacheHit) {
          const page = await convApi.messages(convId)
          hasMoreByConv[convId] = page.hasMore
          // 必须走合并而不是整表赋值：await 可能已把新消息推入该会话，
          // 直接覆盖会让刚收到的消息从当前视图消失（直到重新打开会话）
          mergeServerPage(convId, (page.messages ?? []).slice().reverse())
          loadedFirstPageByConv[convId] = true
        }
      } catch (e) {
        // 会话已失效（被踢 / 已退群）或网络异常：回退选择，避免停在空白会话
        console.warn('[conv] open failed:', e)
        messagesByConv[convId] = []
        rebuildMsgIndex(convId)
        if (currentConvId.value === convId) currentConvId.value = null
        return
      } finally {
        loadingMessages.value = false
      }
    }
    // await 期间用户可能已切到别的会话：继续补齐/上报已读，等于把没看过的消息标成已读
    if (currentConvId.value !== convId) return
    // 断线积压按服务端已读游标补齐；不再用本地消息 id 间隔猜缺口（见 needsBackfill）
    const conv = convById(convId)
    if (needsBackfill(conv)) {
      try {
        await catchUp(convId)
      } catch {
        /* 补齐失败不阻断打开会话，用户仍可继续上翻加载 */
      }
      // catchUp 会连续翻页，期间用户也可能又切了会话
      if (currentConvId.value !== convId) return
    }
    // 等消息真正落地后再上报已读：此前 upToId 只能算到 0，本地清未读而服务端仍记未读
    void syncAgentRuns(convId)
    markRead(convId)
  }

  async function loadMore(convId: number) {
    const list = messagesByConv[convId]
    if (!list || list.length === 0 || !hasMoreByConv[convId]) return
    if ((historyPagesByConv[convId] ?? 0) >= HISTORY_PAGE_CAP) {
      hasMoreByConv[convId] = false
      return
    }
    const oldest = list[0]
    if (!oldest || oldest.id <= 0) return
    loadingMessages.value = true
    try {
      const page = await convApi.messages(convId, oldest.id)
      historyPagesByConv[convId] = (historyPagesByConv[convId] ?? 0) + 1
      hasMoreByConv[convId] = page.hasMore && historyPagesByConv[convId] < HISTORY_PAGE_CAP
      if ((page.messages ?? []).length) {
        messagesByConv[convId] = [...(page.messages ?? []).slice().reverse(), ...list]
        rebuildMsgIndex(convId)
      }
    } catch (e) {
      // 分页失败不影响已有消息，下次滚动会重试
      console.warn('[conv] load more failed:', e)
    } finally {
      loadingMessages.value = false
    }
  }

  /**
   * 打开会话并定位到指定消息（搜索结果用）。
   *
   * 目标可能在尚未加载的早期历史里：最多向前翻 10 页，避免超大群为了
   * 一条旧消息把全部历史拉下来。找到后写入 pendingJumpId，由 MessagePane 滚动高亮。
   */
  // 撤回提示只保留 3 分钟后整条移除，规则与 MessagePane 共用（见 messageRules）。
  // 这里用于判断「跳转过去还能不能看到东西」。
  function isVisibleMessage(m: Message): boolean {
    return recallNoticeVisible(m)
  }

  async function openConversationAtMessage(convId: number, messageId: number): Promise<boolean> {
    pendingJumpId.value = null
    await openConversation(convId)
    // 只有「列表里真的会渲染出来」的消息才算找到：
    // 撤回超过 3 分钟的提示会被 MessagePane 整条移除，那时定位过去只剩空白，
    // pendingJumpId 也会永远清不掉（后续跳转带着脏状态）
    const has = () => {
      const m = msgById(convId, messageId)
      return !!m && isVisibleMessage(m)
    }
    if (has()) {
      pendingJumpId.value = messageId
      return true
    }
    for (let i = 0; i < 10 && hasMoreByConv[convId]; i++) {
      await loadMore(convId)
      if (has()) {
        pendingJumpId.value = messageId
        return true
      }
    }
    return false
  }

  // ===== 已读 =====

  /**
   * convId -> 已上报过的最大已读消息 id。
   * 必须按会话隔离：全局单值会导致在 A 会话上报后，B 会话的同 id 被误判为「已上报」而漏发。
   */
  const lastReportedReadByConv = new Map<number, number>()

  /** 求最大消息 id：循环而非 Math.max(...arr)，避免大数组展开导致 RangeError */
  function maxMessageId(list: Message[] | undefined): number {
    if (!list?.length) return 0
    let max = 0
    for (const m of list) if (m.id > max) max = m.id
    return max
  }

  /**
   * 主区滚到历史位置（不贴底）时置 true：此时新消息不自动已读，
   * 否则用户明明在翻旧消息，红点却被清掉。由 MessagePane 维护。
   */
  const autoReadPaused = ref(false)
  function setAutoReadPaused(v: boolean) {
    autoReadPaused.value = v
  }

  /**
   * read 帧去抖：贴底读活跃群时每条新消息都触发 markRead，maxId 递增导致
   * 每条消息都发一帧 read（上行帧数 ≈ 消息数），服务端按帧查库纯做无用功。
   * 改为 trailing 去抖合并到最新 upToId；本地未读清除仍立即生效，
   * 只有上报帧被合并——对方看到的「已读」最多延迟数百毫秒。
   */
  const readDebounce = new Map<number, ReturnType<typeof setTimeout>>()
  const READ_DEBOUNCE_MS = 300

  function markRead(convId: number) {
    const list = messagesByConv[convId]
    // 消息还没加载完（或加载失败）：此时算不出 upToId，先不清本地未读，
    // 否则本地红点消失、服务端仍记未读，刷新后红点复活
    if (!list) return
    const maxId = maxIdByConv.get(convId) ?? 0
    const conv = convById(convId)
    if (conv) {
      conv.unreadCount = 0
      // 服务端在 MarkRead 时一并清掉；本地同步置 false，否则「有人@我」要等刷新才消失
      conv.mentionUnread = false
      conv.lastReadMessageId = Math.max(conv.lastReadMessageId ?? 0, maxId)
    }
    if (maxId > 0 && maxId !== lastReportedReadByConv.get(convId)) {
      const t = readDebounce.get(convId)
      if (t) clearTimeout(t)
      readDebounce.set(
        convId,
        setTimeout(() => {
          readDebounce.delete(convId)
          // 去抖窗口内可能有更新的消息：重算最新位置，只上报最终值
          const latest = maxIdByConv.get(convId) ?? 0
          if (latest > 0 && latest !== lastReportedReadByConv.get(convId)) {
            // 只有帧真正发出去才记水位：SendFrame 返回 false 时（WS 未连接）帧会被丢弃，
            // 若先记水位，之后重连 resync 也不会再补发，服务端未读永远清不掉
            if (sendFrame({ type: 'read', convId, upToId: latest })) {
              lastReportedReadByConv.set(convId, latest)
              readByConv[convId] = { ...readByConv[convId], [auth.user?.id ?? 0]: latest }
            }
          }
        }, READ_DEBOUNCE_MS),
      )
    }
  }

  // ===== 发送 =====

  /**
   * 发送确认超时。WS 帧可能在「连接看似正常」时丢失（服务端挂起 / 链路抖动），
   * 此时既收不到回显也收不到 error 帧，消息会永远停在 pending（转圈且没有重发入口）。
   * 超时后标记 failed，让用户能看到并重发。
   */
  const PENDING_TIMEOUT = 8000
  const pendingTimers = new Map<string, ReturnType<typeof setTimeout>>()

  function clearPendingTimer(clientMsgId: string) {
    const t = pendingTimers.get(clientMsgId)
    if (t !== undefined) {
      clearTimeout(t)
      pendingTimers.delete(clientMsgId)
    }
  }

  function armPendingTimer(msg: Message) {
    clearPendingTimer(msg.clientMsgId)
    const timer = setTimeout(() => {
      pendingTimers.delete(msg.clientMsgId)
      if (msg.pending) {
        msg.pending = false
        msg.failed = true
      }
    }, PENDING_TIMEOUT)
    pendingTimers.set(msg.clientMsgId, timer)
  }

  /**
   * 发送被服务端拒绝（error 帧带 clientMsgId）：立即把对应的乐观消息标记为失败，
   * 不必等 8 秒超时兜底。clientMsgId 全局唯一，直接查 msgByClient 索引即可，
   * 不用遍历所有会话的消息缓存。
   * 返回是否找到对应消息，调用方据此决定是否提示失败原因。
   */
  function markSendFailed(clientMsgId: string): boolean {
    const msg = msgByClient.get(clientMsgId)
    if (!msg) return false
    clearPendingTimer(clientMsgId)
    if (msg.pending) {
      msg.pending = false
      msg.failed = true
    }
    return true
  }

  /** 发送附加信息：引用、@、转发标记都是可选 */
  interface SendExtra {
    replyToId?: number
    mentions?: number[]
    forwarded?: boolean
  }

  /** 乐观插入 + 发帧。文本与媒体共用同一条链路，只是 msgType/content 不同。 */
  async function pushAndSend(
    convId: number,
    msgType: string,
    content: string,
    extra?: SendExtra,
    agentId?: number,
  ) {
    // 必须用带兜底的 uuid：crypto.randomUUID 只在安全上下文可用，
    // 内网 http 访问时不存在，抛错会让发送链路整段静默中断。
    const clientMsgId = uuid()
    const optimistic: Message = {
      id: nextLocalMessageId(),
      conversationId: convId,
      senderId: auth.user?.id ?? 0,
      clientMsgId,
      msgType,
      content,
      isRecalled: false,
      replyToId: extra?.replyToId ?? null,
      mentions: extra?.mentions,
      forwarded: extra?.forwarded,
      createdAt: new Date().toISOString(),
      pending: true,
    }
    // 引用块要立刻显示：从当前缓存里找被引用的消息，拼一个本地摘要
    if (extra?.replyToId) {
      const target = msgById(convId, extra.replyToId)
      if (target) optimistic.replyTo = localReplyBrief(convId, target)
    }
    const pushList = (messagesByConv[convId] ??= [])
    pushList.push(optimistic)
    indexMsg(convId, pushList[pushList.length - 1])
    // 连接不可用时立即标记失败，避免消息永远停在"发送中"
    //E2EE 会话：文本类消息明文留在乐观气泡里展示，WS 帧发加密后的信封。
    // 媒体消息（视频/图片/音频/文件/贴纸）正文就是对象存储 CDN 链接：不加密直接明文发送，
    // 只对文本类内容做 E2EE；否则接收端解不开就拿不到可播放地址。
    const isMediaPayload = isMediaMsgType(msgType)
    let wire: string
    if (isMediaPayload) {
      wire = content
    } else {
      try {
        wire = await wireContent(convId, content, 'msg')
      } catch {
        optimistic.pending = false
        optimistic.failed = true
        return optimistic
      }
    }
    if (isCipher(wire)) {
      // 加密后服务端抽不到正文里的 /uploads/ 路径，上报保护集防孤儿 GC 误删
      void useE2EEStore()
        .protectURLs(convId, extractUploadRefs(content))
        .catch(() => {})
    }
    const sent = sendFrame(
      agentId
        ? { type: 'agent.invoke', convId, agentId, clientMsgId, content: wire }
        : {
            type: 'chat',
            convId,
            clientMsgId,
            msgType,
            content: wire,
            replyToId: extra?.replyToId,
            mentions: extra?.mentions,
            forwarded: extra?.forwarded,
          },
    )
    if (!sent) {
      optimistic.pending = false
      optimistic.failed = true
      return
    }
    armPendingTimer(optimistic)
    return optimistic
  }

  /** 本地构造引用摘要（仅乐观消息用；服务端回来的帧自带完整版本） */
  function localReplyBrief(convId: number, m: Message): ReplyBrief {
    const name =
      m.senderId === auth.user?.id
        ? (auth.user?.nickname ?? '')
        : memberNickname(convId, m.senderId)
    const text = m.isRecalled ? '' : [...m.content].slice(0, 60).join('')
    return {
      id: m.id,
      senderId: m.senderId,
      senderNickname: name,
      msgType: m.msgType,
      content: text,
      isRecalled: m.isRecalled,
    }
  }

  /**
   * 转发一条消息到另一个会话。
   *
   * 实现是「照搬 content + msgType，打上 forwarded 标记」，不是引用原消息：
   * 转发出去的是一条独立消息，原消息被撤回/删除都不影响它。
   */
  function forwardMessage(targetConvId: number, m: Message) {
    // 已撤回的消息不能转发：转发选择框停留期间原消息可能被撤回，
    // 不判的话会把撤回前的原文发出去（等于撤回被绕过）
    if (!m.content || m.isRecalled || targetConvId === m.conversationId) return false
    pushAndSend(targetConvId, m.msgType, m.content, { forwarded: true })
    return true
  }

  function sendText(convId: number, content: string, extra?: SendExtra) {
    const trimmed = content.trim()
    // 长度上限跟随后台配置（服务端会再校验一次，这里只是提前拦）
    const max = useSiteStore().config.maxMessageLength
    if (!trimmed || trimmed.length > max) return
    void pushAndSend(convId, 'text', trimmed, extra)
  }

  /**
   * 触发 Agent：prompt 仍以调用者的普通消息落库（服务端 agent.invoke 内部完成），
   * 前端只做乐观回显；Agent 的流式回复由 agent_start/agent_delta 驱动。
   * E2EE 会话服务端会拒绝，这里提前拦下，避免乐观消息发出后再失败。
   */
  function sendAgent(convId: number, agentId: number, content: string): boolean {
    const trimmed = content.trim()
    const max = useSiteStore().config.maxMessageLength
    if (!trimmed || trimmed.length > max) return false
    const brief = useAgentsStore().briefOf(convId, agentId)
    if (!brief || !brief.enabled) return false
    if (useE2EEStore().isEnabled(convId)) return false
    void pushAndSend(convId, 'text', trimmed, undefined, agentId)
    return true
  }

  function cancelAgent(convId: number, runId: number): void {
    if (!runId) return
    sendFrame({ type: 'agent.cancel', convId, runId })
  }

  /** 端侧 Agent：E2EE 会话内本地解密上下文、本地生成、加密回复；服务端只见密文。 */
  function sendAgentLocal(
    convId: number,
    agent: { id: number; name: string; avatarColor: string },
    content: string,
  ): boolean {
    const trimmed = content.trim()
    const max = useSiteStore().config.maxMessageLength
    if (!trimmed || trimmed.length > max) return false
    if (!useE2EEStore().isEnabled(convId)) return false
    void (async () => {
      // prompt 仍是普通加密消息：服务端只收到 enc1. 密文。
      // 先等 prompt 写完 WS 帧再发本地回复，保证服务端/历史顺序是「提问 → 回复」。
      await pushAndSend(convId, 'text', trimmed)
      const history = (messagesByConv[convId] ?? [])
        .filter((m) => m.id !== 0 && !m.pending && !isCipher(m.content))
        .slice(-10)
        .map((m) => {
          const who =
            m.senderKind === 'agent'
              ? m.senderAgentName || 'Agent'
              : m.senderId === auth.user?.id
                ? '我'
                : '成员'
          return `${who}: ${m.content}`
        })
      const { runOnDeviceAgent } = await loadOnDeviceAgent()
      const result = await runOnDeviceAgent(trimmed, history)
      const env: AgentEnvelope = {
        v: 1,
        kind: 'agent',
        agent: { id: agent.id, name: agent.name, color: agent.avatarColor },
        text: result.text,
      }
      await pushAgentEnvelope(convId, encodeAgentEnvelope(env), result.text, agent)
    })()
    return true
  }

  async function pushAgentEnvelope(
    convId: number,
    envelope: string,
    displayText: string,
    agent: { id: number; name: string; avatarColor: string },
  ): Promise<void> {
    const clientMsgId = uuid()
    const optimistic: Message = {
      id: nextLocalMessageId(),
      conversationId: convId,
      senderId: auth.user?.id ?? 0,
      senderKind: 'agent',
      senderAgentId: agent.id,
      senderAgentName: agent.name,
      senderAgentAvatarColor: agent.avatarColor,
      clientMsgId,
      msgType: 'text',
      content: displayText,
      isRecalled: false,
      createdAt: new Date().toISOString(),
      pending: true,
    }
    const list = (messagesByConv[convId] ??= [])
    list.push(optimistic)
    indexMsg(convId, optimistic)
    let wire: string
    try {
      wire = await wireContent(convId, envelope, 'msg')
    } catch {
      optimistic.pending = false
      optimistic.failed = true
      return
    }
    // 硬断言：端侧 Agent 回复在 E2EE 会话里必须是密文；任何退回明文的路径
    // 都直接失败，绝不把 Agent 信封/正文发给服务端。
    if (!isCipher(wire)) {
      optimistic.pending = false
      optimistic.failed = true
      return
    }
    const sent = sendFrame({ type: 'chat', convId, clientMsgId, msgType: 'text', content: wire })
    if (!sent) {
      optimistic.pending = false
      optimistic.failed = true
      return
    }
    armPendingTimer(optimistic)
  }

  /**
   * 发送图片 / 语音 / 视频。content 是上传接口返回的相对地址，
   * 后端会再校验它必须落在本站存储下。
   */
  async function sendMedia(
    convId: number,
    msgType: 'image' | 'audio' | 'sticker' | 'video' | 'file',
    url: string,
    extra?: SendExtra,
  ) {
    if (!url) return
    return pushAndSend(convId, msgType, url, extra)
  }

  /**
   * 发送合并转发卡片。content 是精简快照 JSON（见 chat/mergeCard.ts），
   * 走与文本/媒体相同的乐观插入 + WS 帧链路，不新增接口或后端字段。
   * payload 的条数与长度上限已在构造时收敛，这里只兜底非空。
   */
  function sendCard(convId: number, payload: unknown) {
    const content = JSON.stringify(payload)
    if (!content) return
    void pushAndSend(convId, 'chatcard', content, { forwarded: true })
  }

  async function resend(msg: Message) {
    msg.pending = true
    msg.failed = false
    let wire: string
    if (isMediaMsgType(msg.msgType)) {
      // 与首次发送保持一致：媒体/文件消息正文是存储 URL，不加密直发
      wire = msg.content
    } else {
      try {
        wire = await wireContent(msg.conversationId, msg.content, 'msg')
      } catch {
        msg.pending = false
        msg.failed = true
        return
      }
    }
    if (isCipher(wire)) {
      void useE2EEStore()
        .protectURLs(msg.conversationId, extractUploadRefs(msg.content))
        .catch(() => {})
    }
    const sent = sendFrame({
      type: 'chat',
      convId: msg.conversationId,
      clientMsgId: msg.clientMsgId,
      // 必须带上 msgType：否则重发图片/语音会被后端按默认 text 处理，
      // 变成一条内容是 URL 的文本消息
      msgType: msg.msgType,
      content: wire,
      // 转发标记同理，丢了就变成普通消息
      forwarded: msg.forwarded,
      // 引用与 @ 同样要带上：否则重发后本地气泡仍挂引用块，
      // 服务端落库的却是普通消息，别人和刷新后的自己都看不到
      replyToId: msg.replyToId ?? undefined,
      mentions: msg.mentions?.length ? msg.mentions : undefined,
    })
    if (!sent) {
      msg.pending = false
      msg.failed = true
      return
    }
    armPendingTimer(msg)
  }

  function sendTyping(convId: number) {
    sendFrame({ type: 'typing', convId })
  }

  function recallMessage(messageId: number) {
    sendFrame({ type: 'recall', messageId })
  }

  /**
   * 编辑自己的文本消息。服务端会再次校验发送者 / 时限，
   * 这里不做本地乐观更新：等 message_update 帧回来再改，避免服务端拒绝后本地显示错误内容。
   */
  async function editMessage(messageId: number, content: string): Promise<boolean> {
    const trimmed = content.trim()
    const max = useSiteStore().config.maxMessageLength
    if (!trimmed || trimmed.length > max) return false
    const msg = msgById(currentConvId.value ?? 0, messageId)
    if (!msg) return false
    let wire: string
    try {
      wire = await wireContent(msg.conversationId, trimmed, 'edit')
    } catch {
      return false
    }
    return sendFrame({ type: 'edit', messageId, content: wire })
  }

  /** 表情回应：set 表示设置/切换，remove 表示取消 */
  function toggleReaction(messageId: number, emoji: string, remove: boolean): boolean {
    return sendFrame({ type: 'reaction', messageId, emoji, action: remove ? 'remove' : 'set' })
  }

  /** 「仅自己删除」成功后同步本地缓存（服务端已写删除标记） */
  function removeMessageLocal(convId: number, messageId: number) {
    const list = messagesByConv[convId]
    if (!list) return
    messagesByConv[convId] = list.filter((m) => m.id !== messageId)
    rebuildMsgIndex(convId)
  }

  // ===== 会话筛选（分组栏） =====

  const filter = ref<'all' | 'unread' | 'single' | 'group' | 'archived'>('all')

  function setFilter(f: 'all' | 'unread' | 'single' | 'group' | 'archived') {
    filter.value = f
  }

  // ===== 断线重连后对齐服务端状态 =====

  /** 拉取最新一页并与本地合并：保留已读历史，追加断线期间的新消息 */
  async function loadLatest(convId: number) {
    const page = await convApi.messages(convId)
    mergeServerPage(convId, (page.messages ?? []).slice().reverse(), page.hasMore)
  }

  /** 单个会话本地缓存上限：只保留最新 N 条，避免长时间使用后内存无限增长 */
  const MAX_CACHED_MESSAGES = 800

  /** 裁剪缓存并返回被裁掉的条目（保留最新 MAX_CACHED_MESSAGES 条） */
  function trimMessages(list: Message[]): Message[] {
    if (list.length <= MAX_CACHED_MESSAGES) return []
    const removed = list.slice(0, list.length - MAX_CACHED_MESSAGES)
    list.splice(0, removed.length)
    return removed
  }

  /**
   * 把服务端返回的消息合并进本地列表（按 id 去重，按 clientMsgId 确认本地 pending）。
   * 合并后统一按 id 排序：catchUp 从已读游标往后拉到的缺口消息 id 可能小于
   * 已加载的最新页，直接 append 会把旧消息排到新消息之后，聊天记录看起来错乱。
   */
  function mergeServerPage(convId: number, incoming: Message[], hasMore?: boolean) {
    const list = (messagesByConv[convId] ??= [])
    // 排序 / 去重 / 裁剪由纯函数完成：只做一遍线性归并，不再每批重建 Set、Map 与全表排序
    const outcome = mergeServerMessages(
      list,
      incoming,
      {
        byId: (id) => msgById(convId, id),
        byClientId: (clientMsgId) => {
          const local = msgByClient.get(clientMsgId)
          return local && local.conversationId === convId ? local : undefined
        },
        applyIncoming: (local, m) => {
          // 服务端已落库：就地确认，避免重复气泡。
          // 注意服务端对象不含 pending/failed，必须显式清掉——否则 8 秒后
          // PENDING_TIMEOUT 会把一条其实已送达的消息改成「发送失败」
          const priorPlain = !isCipher(local.content) ? local.content : null
          const priorAgent =
            local.senderKind === 'agent'
              ? {
                  kind: local.senderKind,
                  id: local.senderAgentId,
                  name: local.senderAgentName,
                  color: local.senderAgentAvatarColor,
                }
              : null
          // id 由负变正：索引里的旧键必须换掉（旧实现靠整表重建兜底）
          unindexMsg(local)
          Object.assign(local, m)
          // E2EE：乐观消息本地是明文，服务端分页返回密文时保留明文，避免闪烁
          if (priorPlain !== null && isCipher(local.content)) local.content = priorPlain
          // 端侧 Agent 回复的服务端 sender 是用户本人：分页覆盖不能抹掉本地 Agent 标记
          if (priorAgent) {
            local.senderKind = 'agent'
            local.senderAgentId = priorAgent.id
            local.senderAgentName = priorAgent.name
            local.senderAgentAvatarColor = priorAgent.color
          }
          local.pending = false
          local.failed = false
          if (local.clientMsgId) clearPendingTimer(local.clientMsgId)
          indexMsg(convId, local)
        },
      },
      MAX_CACHED_MESSAGES,
    )

    for (const { incoming: m, existing: local } of outcome.resolved) {
      // 新落库的消息增量入索引；命中本地 pending 时已在 applyIncoming 里换好键
      if (!local) indexMsg(convId, m)
      // E2EE 历史消息：异步解密回填；解密前渲染层按密文占位。
      const target = local ?? m
      if (isCipher(target.content)) {
        decryptIncoming(
          convId,
          target.content,
          (plain) => {
            applyPlainToMessage(target, plain)
            // 解密完成后同步会话列表预览（含本地缓存命中的最后一页）
            const cv = convById(convId)
            if (
              cv &&
              cv.lastMessageId === target.id &&
              plain !== DECRYPT_PENDING_TEXT &&
              !isCipher(target.content)
            ) {
              cv.lastMessagePreview = target.content
              cv.lastMessageType = target.msgType
            }
          },
          target.content,
          {
            priority: 'history',
            dedupeKey: target.id > 0 ? String(target.id) : target.clientMsgId,
          },
        )
      } else if (target.id > 0 && target.msgType === 'text') {
        // 本地缓存已解密且会话列表仍为服务端加密占位：回填明文预览
        const cv = convById(convId)
        if (cv && cv.lastMessageId === target.id && cv.lastMessageType === 'encrypted') {
          cv.lastMessagePreview = target.content
          cv.lastMessageType = target.msgType
        }
      }
    }

    // 写回原数组：组件与其他读写点持有的是同一个引用，不能整体替换
    list.length = outcome.list.length
    for (let i = 0; i < outcome.list.length; i++) list[i] = outcome.list[i] as Message
    for (const m of outcome.dropped) unindexMsg(m)
    // 裁剪过说明本地已丢弃更早的消息，hasMore 必须保持 true 才能继续上翻
    if (hasMore !== undefined && list.length)
      hasMoreByConv[convId] = outcome.dropped.length ? true : hasMore
    schedulePersistMessages(convId)
  }

  /**
   * 断线后按服务端已读游标补齐积压：积压超过一页时，最新一页（首屏 / loadLatest）
   * 只盖住顶部 30 条，从游标向后拉到本地最新一条为止；最多 10 页（约 1000 条）。
   *
   * 只处理「未读 > 0」这一种权威信号。过去还按本地相邻消息 id 的差值猜「游标下方
   * 缺口」，但 id 是全局自增主键，其他会话交错写入也会撑出假空洞——多端已读越过
   * 缺口时，用户上翻历史会自然补齐，不值得为它每次重连空扫并重复拉同一批消息。
   */
  async function catchUp(convId: number) {
    const conv = convById(convId)
    if (!conv || !needsBackfill(conv)) return
    const list = messagesByConv[convId] ?? []
    const lastRead = conv.lastReadMessageId ?? 0
    const topLoaded = maxMessageId(list)
    const batch = await collectBackfillMessages(lastRead, topLoaded, (after) =>
      convApi.messagesAfter(convId, after, 100),
    )
    if (batch.messages.length) mergeServerPage(convId, batch.messages)
    conv.lastReadMessageId = Math.max(conv.lastReadMessageId ?? 0, batch.afterId)
  }

  /** 重连后调用：重拉会话列表与当前会话最新消息（断线期间的增量无法从帧恢复） */
  async function resync() {
    try {
      await loadConversations()
      const id = currentConvId.value
      if (id !== null) {
        await loadLatest(id)
        // 断线期间积压超过一页时，仅拉最新页会漏消息：按服务端已读游标补齐
        const conv = convById(id)
        if (needsBackfill(conv)) await catchUp(id)
        // 上面都是 await：期间用户可能已切到别的会话，不能把原会话未读误清。
        if (currentConvId.value !== id) return
        void syncAgentRuns(id)
        markRead(id)
      }
    } catch {
      /* 忽略：用户切换会话时会重新拉取 */
    }
  }

  // ===== 上行出口（由 ws store 注入，避免循环 import） =====

  /** 返回是否真的写出（连接断开时为 false，调用方据此标记失败） */
  let frameSender: ((frame: ClientFrame) => boolean) | null = null

  function bindSender(sender: (frame: ClientFrame) => boolean) {
    frameSender = sender
  }

  /**
   * E2EE 本地搜索：服务端排除了 enc1. 密文，改为在本地已解密的消息与消息缓存中搜索。
   * 仅返回文本类、已解密、未撤回的消息；结果形状与 /api/search/messages 一致。
   */
  async function searchLocalEncryptedMessages(
    kw: string,
    convId?: number,
    limit = 20,
  ): Promise<SearchHit[]> {
    const keyword = kw.trim().toLowerCase()
    if (!keyword) return []
    const matched = new Map<number, Message>()
    const add = (list: Message[]) => {
      for (const m of list) {
        if (!searchableMessage(m)) continue
        if (!contentMatches(m, keyword)) continue
        matched.set(m.id, m)
      }
    }
    for (const [key, list] of Object.entries(messagesByConv)) {
      const cid = Number(key)
      if (convId && cid !== convId) continue
      add(list)
    }
    // 单会话搜索只读该会话的缓存记录（一次 get）；旧实现无论搜哪个会话都
    // getAll 整个缓存库再按前缀过滤，几万条消息的副本全读一遍还要反序列化。
    // 全局搜索仍读全量，命中 messageCache 内部 5 秒 TTL 复用。
    if (convId) {
      const one = await loadCachedMessages(cacheScope(), convId)
      if (one) add(one.messages)
    } else {
      for (const record of await loadAllCachedMessages(cacheScope())) add(record.messages)
    }
    return [...matched.values()]
      .sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
      .slice(0, limit)
      .map((m) => {
        const c = convById(m.conversationId)
        return {
          messageId: m.id,
          conversationId: m.conversationId,
          convType: c?.type ?? 2,
          convName: c?.name ?? c?.peer?.nickname ?? '',
          senderId: m.senderId,
          senderNickname: memberNickname(m.conversationId, m.senderId),
          msgType: m.msgType,
          content: m.content,
          createdAt: m.createdAt,
        }
      })
  }

  function sendFrame(frame: ClientFrame): boolean {
    return frameSender?.(frame) ?? false
  }

  /**
   * 发送消息正文：E2EE 会话先加密；乐观消息始终保留明文本地展示。
   * 返回用于 WS 帧的 content（明文会话原样返回）。
   */
  async function wireContent(
    convId: number,
    content: string,
    purpose: 'msg' | 'edit',
  ): Promise<string> {
    const e2ee = useE2EEStore()
    if (!e2ee.isEnabled(convId)) return content
    const enc = await e2ee.encrypt(convId, content, purpose)
    // 加密失败绝不降级发明文：宁可消息失败，也不能在加密会话里泄露正文
    if (enc === null) throw new Error('加密失败，消息未发送')
    return enc
  }

  /** 接收消息正文：E2EE 密文异步解密并回填；返回是否发生了异步回填。 */
  type PendingDecrypt = {
    controller: AbortController
    sinks: Array<{ apply: (plain: string) => void; fallback: string }>
  }
  const pendingDecrypts = new Map<string, PendingDecrypt>()

  function cancelPendingDecrypts(convId?: number): void {
    const prefix = convId === undefined ? undefined : `${convId}\u0000`
    for (const [key, task] of pendingDecrypts) {
      if (prefix !== undefined && !key.startsWith(prefix)) continue
      pendingDecrypts.delete(key)
      task.controller.abort()
      for (const sink of task.sinks) sink.apply(sink.fallback)
    }
  }

  function decryptIncoming(
    convId: number,
    content: string,
    apply: (plain: string) => void,
    fallback: string,
    options?: { priority?: 'realtime' | 'history'; dedupeKey?: string },
  ): void {
    if (!isCipher(content)) return
    const key = `${convId}\u0000${options?.dedupeKey ?? content}`
    const existing = pendingDecrypts.get(key)
    if (existing) {
      existing.sinks.push({ apply, fallback })
      apply(DECRYPT_PENDING_TEXT)
      return
    }
    const e2ee = useE2EEStore()
    const request: PendingDecrypt = {
      controller: new AbortController(),
      sinks: [{ apply, fallback }],
    }
    pendingDecrypts.set(key, request)
    // Keep encrypted messages in a short pending state while the key is being
    // loaded (for example while another account session is unlocking).
    apply(DECRYPT_PENDING_TEXT)
    void e2ee
      .decrypt(convId, content, 'msg', {
        signal: request.controller.signal,
        priority: options?.priority,
      })
      .then((plain) => {
        if (pendingDecrypts.get(key) !== request) return
        pendingDecrypts.delete(key)
        for (const sink of request.sinks) sink.apply(plain ?? sink.fallback)
      })
      .catch(() => {
        if (pendingDecrypts.get(key) !== request) return
        pendingDecrypts.delete(key)
        for (const sink of request.sinks) sink.apply(sink.fallback)
      })
  }

  /** 解密后的明文可能是端侧 Agent 信封：渲染为 Agent 气泡；否则按普通文本回填。 */
  /** 从解密后的正文中识别 @ 成员（服务端对密文清空 mentions，改由客户端本地还原）。 */
  function detectMentionsInText(convId: number, text: string): number[] {
    const members = (membersByConv[convId] ?? []).map((m) => ({
      id: m.user.id,
      nickname: m.user.nickname,
    }))
    return detectMentionIds(text, members)
  }

  function applyDecryptedMentions(convId: number, msg: Message, notify: boolean): void {
    if (msg.msgType !== 'text' || !msg.content || msg.content.startsWith('enc1.') || msg.content.startsWith('enc2.')) return
    const ids = detectMentionsInText(convId, msg.content)
    if (ids.length && !msg.mentions?.length) msg.mentions = ids
    const me = auth.user?.id
    if (notify && me && ids.includes(me) && msg.senderId !== me && msg.senderKind !== 'agent') {
      const c = convById(convId)
      if (c && c.type === 2) c.mentionUnread = true
    }
  }

  function applyPlainToMessage(msg: Message, plain: string, notifyMention = false): void {
    if (plain === DECRYPT_PENDING_TEXT) {
      if (isCipher(msg.content)) {
        if (!msg.cipherContent) msg.cipherContent = msg.content
        msg.decrypting = true
      }
    } else {
      msg.decrypting = false
    }
    const env = decodeAgentEnvelope(plain)
    if (!env) {
      msg.content = plain
      applyDecryptedMentions(msg.conversationId, msg, notifyMention)
      return
    }
    msg.content = env.text
    msg.senderKind = 'agent'
    msg.senderAgentId = env.agent.id || undefined
    msg.senderAgentName = env.agent.name
    msg.senderAgentAvatarColor = env.agent.color
    schedulePersistMessages(msg.conversationId)
  }

  // ===== Agent 流式气泡 =====

  const agentStreamSeq = new Map<number, number>() // runId -> 已应用的最大 seq

  /** 创建（或复用）某个 run 的临时气泡；最终消息到达后 id 换成服务端 messageId。 */
  function ensureAgentStream(
    convId: number,
    runId: number,
    agentId: number,
    startedAt: string,
  ): Message | undefined {
    if (!convId || !runId) return undefined
    const existing = agentStreams[runId]
    if (existing) return existing
    const agents = useAgentsStore()
    const brief = agents.briefOf(convId, agentId)
    const msg: Message = {
      id: nextLocalMessageId(),
      conversationId: convId,
      senderId: 0,
      senderKind: 'agent',
      senderAgentId: agentId,
      senderAgentName: brief?.name ?? 'Agent',
      senderAgentAvatarColor: brief?.avatarColor ?? '#0052D9',
      // 与服务端最终回复的 clientMsgId 对齐（ws/agent.go: ar-<runId>），
      // 最终 message 帧到达时可直接替换临时气泡，而不是再插一条重复消息。
      clientMsgId: `ar-${runId}`,
      msgType: 'text',
      content: '',
      isRecalled: false,
      createdAt: startedAt || new Date().toISOString(),
      pending: true,
      agentRunId: runId,
    }
    const list = (messagesByConv[convId] ??= [])
    list.push(msg)
    indexMsg(convId, msg)
    agentStreams[runId] = msg
    agentStreamSeq.set(runId, 0)
    agentStreamByClient.set(msg.clientMsgId, runId)
    if (!brief) {
      // 名字/颜色通常已由 composer 预热；未加载时异步补一次，不阻塞首字。
      void agents.loadConvAgents(convId).then(() => {
        const b = agents.briefOf(convId, agentId)
        if (b && agentStreams[runId] === msg) {
          msg.senderAgentName = b.name
          msg.senderAgentAvatarColor = b.avatarColor
        }
      })
    }
    return msg
  }

  function finishAgentStream(msg: Message, messageId: number, failed: boolean, at?: string): void {
    if (!messageId) return
    const convId = msg.conversationId
    const runId = msg.agentRunId
    unindexMsg(msg)
    msg.id = messageId
    msg.pending = false
    msg.failed = failed
    if (at) msg.createdAt = at
    indexMsg(convId, msg)
    if (runId) {
      delete agentStreams[runId]
      agentStreamSeq.delete(runId)
    }
    agentStreamByClient.delete(msg.clientMsgId)
    const conv = convById(convId)
    if (conv) {
      conv.lastMessageId = messageId
      conv.lastMessageAt = msg.createdAt
      conv.lastMessagePreview = msg.content
      conv.lastMessageType = msg.msgType
      reorderConversation(convId)
    }
  }

  function removeAgentStream(msg: Message): void {
    const convId = msg.conversationId
    const runId = msg.agentRunId
    const list = messagesByConv[convId]
    const idx = list?.indexOf(msg) ?? -1
    if (idx >= 0) list?.splice(idx, 1)
    unindexMsg(msg)
    if (runId) {
      delete agentStreams[runId]
      agentStreamSeq.delete(runId)
    }
    agentStreamByClient.delete(msg.clientMsgId)
  }

  function handleAgentToolCall(frame: Extract<ServerFrame, { type: 'agent_tool_call' }>): void {
    if (!frame.approvalId) return // 只读工具不产生审批卡片
    agentApprovals[frame.approvalId] = {
      approvalId: frame.approvalId,
      runId: frame.runId,
      convId: frame.convId,
      tool: frame.tool,
      risk: frame.risk,
      argsSummary: frame.argsSummary,
      status: 'pending',
    }
  }

  function handleAgentApproval(frame: Extract<ServerFrame, { type: 'agent_approval' }>): void {
    const cur = agentApprovals[frame.approvalId]
    if (!cur) return
    cur.status = frame.status
    if (frame.expiresAt) cur.expiresAt = frame.expiresAt
  }

  function clearApprovalsForRun(runId: number): void {
    for (const a of Object.values(agentApprovals)) {
      if (a.runId === runId && a.status === 'pending') a.status = 'canceled'
    }
  }

  function pendingApprovalFor(convId: number): AgentApprovalState | null {
    return (
      Object.values(agentApprovals).find((a) => a.convId === convId && a.status === 'pending') ??
      null
    )
  }

  /**
   * 我能否审批该 run 的工具调用：触发者本人或群主/管理员。
   * 服务端只把参数快照发给可审批人；普通成员重放时不会补审批卡片。
   */
  function canApproveRun(run: AgentRun): boolean {
    const uid = auth.user?.id ?? 0
    if (!uid) return false
    if (run.userId === uid) return true
    const me = membersByConv[run.convId]?.find((m) => m.userId === uid)
    return me?.role === 'owner' || me?.role === 'admin'
  }

  function approveAgent(convId: number, approvalId: number, decision: 'approve' | 'reject'): void {
    if (!approvalId) return
    sendFrame({ type: 'agent.approve', convId, approvalId, decision })
  }

  function handleAgentStart(frame: Extract<ServerFrame, { type: 'agent_start' }>): void {
    ensureAgentStream(frame.convId, frame.runId, frame.agentId, frame.startedAt)
  }

  function handleAgentDelta(frame: Extract<ServerFrame, { type: 'agent_delta' }>): void {
    const msg = agentStreams[frame.runId]
    if (!msg) return
    const applied = agentStreamSeq.get(frame.runId) ?? 0
    if (frame.seq <= applied) return
    agentStreamSeq.set(frame.runId, frame.seq)
    msg.content += frame.text
    streamTick.value += 1
  }

  function handleAgentEnd(frame: Extract<ServerFrame, { type: 'agent_end' }>): void {
    clearApprovalsForRun(frame.runId)
    const msg = agentStreams[frame.runId]
    if (!msg) return
    finishAgentStream(msg, frame.messageId, false, frame.endedAt)
    streamTick.value += 1
  }

  function handleAgentError(frame: Extract<ServerFrame, { type: 'agent_error' }>): void {
    if (frame.runId) clearApprovalsForRun(frame.runId)
    if (!frame.runId) {
      // invoke 级失败：没有 run，乐观 prompt 用 clientMsgId 直接标失败
      if (frame.clientMsgId) markSendFailed(frame.clientMsgId)
      if (frame.reason) void MessagePlugin.error(frame.reason)
      return
    }
    const msg = agentStreams[frame.runId]
    if (msg) {
      if (frame.messageId) {
        finishAgentStream(msg, frame.messageId, true)
      } else {
        removeAgentStream(msg)
      }
      streamTick.value += 1
    }
    if (frame.reason) void MessagePlugin.error(frame.reason)
  }

  /** 最终 message 帧先于 agent_end 到达：用服务端消息替换临时气泡。 */
  function confirmAgentStream(frame: Extract<ServerFrame, { type: 'message' }>): boolean {
    if (frame.from.kind !== 'agent' || !frame.clientMsgId) return false
    const streamed = msgByClient.get(frame.clientMsgId)
    if (!streamed || streamed.senderKind !== 'agent') return false
    const convId = frame.convId
    const list = (messagesByConv[convId] ??= [])
    const idx = list.indexOf(streamed)
    unindexMsg(streamed)
    const confirmed: Message = {
      id: frame.id,
      conversationId: convId,
      senderId: 0,
      senderKind: 'agent',
      senderAgentId: frame.from.agentId ?? streamed.senderAgentId,
      senderAgentName: frame.from.nickname || streamed.senderAgentName,
      senderAgentAvatarColor: frame.from.avatarColor || streamed.senderAgentAvatarColor,
      clientMsgId: frame.clientMsgId,
      msgType: frame.msgType,
      content: frame.content,
      isRecalled: false,
      replyToId: frame.replyToId ?? null,
      replyTo: frame.replyTo ?? null,
      mentions: frame.mentions,
      forwarded: frame.forwarded,
      createdAt: frame.createdAt,
    }
    if (idx >= 0) list.splice(idx, 1, confirmed)
    else list.push(confirmed)
    indexMsg(convId, confirmed)
    for (const m of trimMessages(list)) unindexMsg(m)
    const runId = streamed.agentRunId
    if (runId) {
      delete agentStreams[runId]
      agentStreamSeq.delete(runId)
    }
    agentStreamByClient.delete(frame.clientMsgId)
    const conv = convById(convId)
    if (conv) {
      conv.lastMessageId = frame.id
      conv.lastMessageAt = frame.createdAt
      conv.lastMessagePreview = frame.content
      conv.lastMessageType = frame.msgType
      reorderConversation(convId)
    }
    return true
  }

  /** 断线/切换设备后补 running run 的增量；最终消息仍由普通消息补齐。 */
  async function replayAgentRun(run: AgentRun): Promise<void> {
    if (run.status !== 'running') return
    try {
      const res = await agentApi.run(run.convId, run.id, 0)
      const msg = ensureAgentStream(run.convId, run.id, run.agentId, run.startedAt)
      if (!msg || !res) return
      // 审批卡片只给可审批人补；普通成员拿不到参数摘要，也不应看到待批准卡片。
      await loadMembers(run.convId)
      const canApprove = canApproveRun(run)
      for (const ev of res.events ?? []) {
        if (ev.kind === 'delta' && ev.text) {
          const applied = agentStreamSeq.get(run.id) ?? 0
          if (ev.seq <= applied) continue
          agentStreamSeq.set(run.id, ev.seq)
          msg.content += ev.text
          continue
        }
        const payload = (ev.payload ?? {}) as Record<string, unknown>
        if (canApprove && ev.kind === 'tool_call' && typeof payload.approvalId === 'number') {
          handleAgentToolCall({
            type: 'agent_tool_call',
            convId: run.convId,
            runId: run.id,
            approvalId: payload.approvalId as number,
            tool: String(payload.tool ?? ''),
            risk: String(payload.risk ?? ''),
            argsSummary: String(payload.argsSummary ?? ''),
            seq: ev.seq,
          })
        } else if (ev.kind === 'approval' && typeof payload.approvalId === 'number') {
          handleAgentApproval({
            type: 'agent_approval',
            convId: run.convId,
            runId: run.id,
            approvalId: payload.approvalId as number,
            status: payload.status as AgentApprovalState['status'],
            expiresAt: payload.expiresAt as string | undefined,
            seq: ev.seq,
          })
        }
      }
      streamTick.value += 1
      const latest = res.run
      if (latest && latest.status !== 'running') {
        if (latest.messageId && msgById(run.convId, latest.messageId)) {
          // 最终消息已随 loadLatest 落到列表，临时气泡直接丢弃
          removeAgentStream(msg)
        } else if (latest.messageId) {
          finishAgentStream(msg, latest.messageId, latest.status !== 'done', latest.endedAt)
        } else {
          removeAgentStream(msg)
        }
      }
    } catch {
      /* 重放失败不影响普通消息补齐 */
    }
  }

  async function syncAgentRuns(convId: number): Promise<void> {
    try {
      const runs = await agentApi.runs(convId, 20)
      for (const run of Array.isArray(runs) ? runs : []) {
        if (run.status === 'running') void replayAgentRun(run)
      }
    } catch {
      /* 无 Agent 运行或接口异常：忽略 */
    }
  }

  // ===== 下行帧处理（ws store 转发） =====

  function handleServerFrame(frame: ServerFrame) {
    switch (frame.type) {
      case 'message': {
        handleIncomingMessage(frame)
        break
      }
      case 'recall': {
        const list = messagesByConv[frame.convId]
        const msg = msgById(frame.convId, frame.messageId)
        if (msg) {
          msg.isRecalled = true
          // 服务端时间优先；老服务端/丢字段时用本地时间兜底
          msg.recalledAt = frame.recalledAt ?? new Date().toISOString()
        }
        // 引用块里的快照也要跟着变：否则别人看到的是撤回前的原文，
        // 而重新进会话（服务端 AttachReply 取实时值）又会变，前后不一致
        for (const m of list ?? []) {
          if (m.replyTo?.id === frame.messageId) m.replyTo.isRecalled = true
        }
        // 正在编辑这条消息：直接退出编辑态，否则要等提交时才被服务端拒绝
        if (editingMessage.value?.id === frame.messageId) setEditingMessage(null)
        const conv = convById(frame.convId)
        if (conv && conv.lastMessageId === frame.messageId) {
          // 空内容 + 合成类型：列表按当前语言显示「消息已撤回」，
          // 而不是把中文写死在 store 里（英文界面也会是中文）
          conv.lastMessagePreview = ''
          conv.lastMessageType = 'recalled'
        }
        // 服务端撤回时会同步扣未读（RecallUnreadAdjust），本地也要扣，
        // 否则侧栏红点会比服务端多 1，直到切会话/刷新才对齐
        if (conv && frame.messageId > (conv.lastReadMessageId ?? 0)) {
          conv.unreadCount = Math.max(0, conv.unreadCount - 1)
        }
        break
      }
      case 'message_update': {
        const list = messagesByConv[frame.convId]
        const msg = msgById(frame.convId, frame.id)
        if (msg) {
          msg.editedAt = frame.editedAt
          if (isCipher(frame.content)) {
            decryptIncoming(
              frame.convId,
              frame.content,
              (plain) => {
                if (msg) applyPlainToMessage(msg, plain, true)
                for (const m of list ?? []) {
                  if (m.replyTo?.id === frame.id) m.replyTo.content = plain
                }
                const cv = convById(frame.convId)
                if (cv && cv.lastMessageId === frame.id)
                  cv.lastMessagePreview = isCipher(plain) ? '' : plain
              },
              // 编辑帧同一消息 id 的密文会变化，不能按 id 去重，回退按 content 去重
              frame.content,
            )
          } else {
            msg.content = frame.content
            for (const m of list ?? []) {
              if (m.replyTo?.id === frame.id) m.replyTo.content = frame.content
            }
          }
        }
        if (editingMessage.value?.id === frame.id) {
          editingMessage.value.content = frame.content
        }
        const conv = convById(frame.convId)
        if (conv && conv.lastMessageId === frame.id) conv.lastMessagePreview = frame.content
        break
      }
      case 'reaction': {
        applyReactionFrame(frame)
        break
      }
      case 'read': {
        // 自己账号的已读：广播会同时到达本人其他在线端，用来同步清未读
        if (frame.userId === auth.user?.id) {
          const conv = convById(frame.convId)
          if (conv) {
            // 其他端可能只读到更早的位置：只有读到的位置覆盖了本端最新消息时才清未读，
            // 否则会误清掉本端尚未看到的消息（刷新后红点又回来）
            const latest = conv.lastMessageId ?? 0
            if (latest === 0 || frame.upToId >= latest) {
              conv.unreadCount = 0
              conv.mentionUnread = false
            }
            conv.lastReadMessageId = Math.max(conv.lastReadMessageId ?? 0, frame.upToId)
          }
        }
        ;(readByConv[frame.convId] ??= {})[frame.userId] = frame.upToId
        break
      }
      case 'message_delivered': {
        const m = msgById(frame.convId, frame.messageId)
        if (m) m.deliveredAt = new Date().toISOString()
        break
      }
      case 'message_admin_deleted': {
        removeMessageLocal(frame.convId, frame.messageId)
        // 预览/未读本地增量修正（与撤回帧同款）：被删的是最后一条时，预览回退到
        // 现在的最后一条；未读也同步扣减。只有「被删的是最后一条但本地没有这个
        // 会话的消息缓存」时才退回全量拉列表——那一种算不出新的预览。
        const conv = convById(frame.convId)
        const list = messagesByConv[frame.convId]
        if (conv) {
          if (frame.messageId > (conv.lastReadMessageId ?? 0)) {
            conv.unreadCount = Math.max(0, conv.unreadCount - 1)
          }
          if (conv.lastMessageId === frame.messageId) {
            const last = list?.length ? list[list.length - 1] : undefined
            if (last) {
              conv.lastMessageId = last.id
              conv.lastMessagePreview = last.isRecalled ? '' : last.content
              conv.lastMessageType = last.isRecalled ? 'recalled' : last.msgType
              conv.lastMessageAt = last.createdAt
              reorderConversation(frame.convId)
            } else {
              void loadConversations().catch(() => undefined)
            }
          }
        }
        break
      }
      case 'typing': {
        if (frame.userId === auth.user?.id) break
        ;(typingByConv[frame.convId] ??= {})[frame.userId] = Date.now() + 3000
        break
      }
      case 'e2ee_state': {
        // 群主/管理员切换会话加密时，其他端就地同步开关，避免继续按旧加密态收发。
        useE2EEStore().applyRemoteState(frame.convId, frame.enabled)
        break
      }
      case 'agent_start': {
        handleAgentStart(frame)
        break
      }
      case 'agent_delta': {
        handleAgentDelta(frame)
        break
      }
      case 'agent_tool_call': {
        handleAgentToolCall(frame)
        break
      }
      case 'agent_approval': {
        handleAgentApproval(frame)
        break
      }
      case 'agent_end': {
        handleAgentEnd(frame)
        break
      }
      case 'agent_error': {
        handleAgentError(frame)
        break
      }
      case 'conv_change': {
        // meta 帧 = 成员/群名/公告变了：清成员缓存并通知详情面板重拉，
        // 列表里的群名/头像/成员数也可能变了，需要重拉一次。
        if (frame.meta) {
          if (frame.convId) delete membersByConv[frame.convId]
          convChangeTick.value++
          // Agent 绑定变化也走 meta 帧：刷新当前会话可见的 Agent 列表
          if (frame.convId) void useAgentsStore().loadConvAgents(frame.convId, true)
          void loadConversations().catch(() => undefined)
          break
        }
        // 普通帧只是「有新消息」：message 帧已经把本地摘要（最后一条/未读）更新过了。
        // 旧实现在这里无条件全量重拉 /api/conversations —— 群里每来一条别人的消息
        // 就是一次全量请求 + 整份会话数组换引用（列表、分组栏、聊天页全部重渲）。
        // 只有「本地还没有这个会话」（新会话/刚被拉进群）时才需要补拉。
        if (frame.convId && !conversations.value.some((c) => c.id === frame.convId)) {
          void loadConversations().catch(() => undefined)
        }
        break
      }
    }
  }

  /** 表情回应增量：服务端只广播变化，前端按计数增减并维护 mine */
  function applyReactionFrame(frame: Extract<ServerFrame, { type: 'reaction' }>) {
    const msg = msgById(frame.convId, frame.messageId)
    if (!msg) return
    const views = (msg.reactions ?? []).map((r) => ({ ...r }))
    const dec = (emoji: string) => {
      const r = views.find((x) => x.emoji === emoji)
      if (r) r.count = Math.max(0, r.count - 1)
    }
    const inc = (emoji: string) => {
      let r = views.find((x) => x.emoji === emoji)
      if (!r) {
        r = { emoji, count: 0, mine: false }
        views.push(r)
      }
      r.count++
    }
    const clearMine = (emoji: string) => {
      const r = views.find((x) => x.emoji === emoji)
      if (r) r.mine = false
    }
    const mine = frame.userId === auth.user?.id
    if (frame.action === 'remove') {
      dec(frame.emoji)
      if (mine) clearMine(frame.emoji)
    } else {
      if (frame.before && frame.before !== frame.emoji) {
        dec(frame.before)
        if (mine) clearMine(frame.before)
      }
      inc(frame.emoji)
      if (mine) {
        const r = views.find((x) => x.emoji === frame.emoji)
        if (r) r.mine = true
      }
    }
    msg.reactions = views
      .filter((r) => r.count > 0)
      .sort((a, b) => b.count - a.count || a.emoji.localeCompare(b.emoji))
  }

  function handleIncomingMessage(frame: Extract<ServerFrame, { type: 'message' }>) {
    const convId = frame.convId
    const list = (messagesByConv[convId] ??= [])

    // 自己发出的回显：优先按 clientMsgId 替换 pending（索引 O(1) 定位）
    if (frame.from.id === auth.user?.id) {
      const pending = frame.clientMsgId ? msgByClient.get(frame.clientMsgId) : undefined
      const pendingIdx = pending ? list.indexOf(pending) : -1
      const confirmed: Message = {
        id: frame.id,
        conversationId: convId,
        senderId: frame.from.id,
        senderKind: pending?.senderKind,
        senderAgentId: pending?.senderAgentId,
        senderAgentName: pending?.senderAgentName,
        senderAgentAvatarColor: pending?.senderAgentAvatarColor,
        clientMsgId: frame.clientMsgId ?? '',
        msgType: frame.msgType,
        // E2EE 命中乐观消息时保留本地明文（服务端回显的是密文），
        // 避免自己发的消息先变密文再异步解开、或解密失败变空白
        content: pending ? pending.content : frame.content,
        isRecalled: false,
        replyToId: frame.replyToId ?? null,
        replyTo: frame.replyTo ?? null,
        mentions: frame.mentions,
        forwarded: frame.forwarded,
        createdAt: frame.createdAt,
      }
      if (frame.clientMsgId) clearPendingTimer(frame.clientMsgId)
      if (pendingIdx >= 0) {
        const old = list[pendingIdx]
        list.splice(pendingIdx, 1, confirmed)
        // 旧的乐观消息（负 id）从 id 索引摘除，避免残留孤儿条目
        unindexMsg(old)
        indexMsg(convId, list[pendingIdx])
      } else if (!msgById(convId, frame.id)) {
        list.push(confirmed)
        indexMsg(convId, list[list.length - 1])
      }
      for (const m of trimMessages(list)) unindexMsg(m)
      // E2EE：多端场景本端未发过、别的端发的消息回显为密文，异步解密回填；
      // 本端刚发的乐观消息本就是明文，confirmed.content 是密文时也会在这里解开。
      const ownCipher = isCipher(confirmed.content)
      if (!pending && ownCipher) {
        decryptIncoming(
          convId,
          confirmed.content,
          (plain) => {
            confirmed.content = plain
            applyDecryptedMentions(convId, confirmed, true)
            const cc = convById(convId)
            if (cc && cc.lastMessageId === frame.id) {
              cc.lastMessagePreview = isCipher(plain) ? '' : plain
              cc.lastMessageType = isCipher(plain) ? 'encrypted' : frame.msgType
            }
          },
          confirmed.content,
          {
            dedupeKey: confirmed.id > 0 ? String(confirmed.id) : confirmed.clientMsgId,
          },
        )
      }
      // 发送者本端不会收到「纯新消息」的 conv_change，列表摘要只能在这里更新；
      // 漏更新会出现「消息已发出，但会话列表的预览与时间还是上一条」。
      // E2EE 回显的 frame.content 是 enc1. 密文：列表预览用本地明文（pending），
      // 无法立即解密时先标成加密消息，绝不让密文直接进入侧栏预览。
      const sentConv = convById(convId)
      if (sentConv) {
        sentConv.lastMessageId = frame.id
        sentConv.lastMessageAt = frame.createdAt
        if (pending) {
          sentConv.lastMessagePreview = isCipher(pending.content) ? '' : pending.content
          sentConv.lastMessageType = isCipher(pending.content) ? 'encrypted' : frame.msgType
        } else if (ownCipher) {
          sentConv.lastMessagePreview = ''
          sentConv.lastMessageType = 'encrypted'
        } else {
          sentConv.lastMessagePreview = frame.content
          sentConv.lastMessageType = frame.msgType
        }
        reorderConversation(convId)
      }
      // 不要把发送水位直接写成 frame.id：该会话此前可能还有未读（例如把消息
      // 转发到一个尚未打开的会话），提前记下水位会让之后打开会话时跳过 read
      // 上报，服务端未读数永远清不掉。已读游标以服务端为准，打开会话时再上报。
      return
    }

    // Agent 最终回复：优先替换同 run 的临时流式气泡，避免重复一条
    if (confirmAgentStream(frame)) return
    if (msgById(convId, frame.id)) return
    list.push({
      id: frame.id,
      conversationId: convId,
      senderId: frame.from.id,
      senderKind: frame.from.kind === 'agent' ? 'agent' : undefined,
      senderAgentId: frame.from.agentId,
      senderAgentName: frame.from.nickname,
      senderAgentAvatarColor: frame.from.avatarColor,
      clientMsgId: frame.clientMsgId ?? '',
      msgType: frame.msgType,
      content: frame.content,
      isRecalled: false,
      replyToId: frame.replyToId ?? null,
      replyTo: frame.replyTo ?? null,
      mentions: frame.mentions,
      forwarded: frame.forwarded,
      createdAt: frame.createdAt,
    })
    indexMsg(convId, list[list.length - 1])
    for (const m of trimMessages(list)) unindexMsg(m)
    const newMsg = list[list.length - 1]!
    const incomingCipher = isCipher(newMsg.content)
    if (incomingCipher) {
      // 解密失败时保留原始密文（fallback = 原文），不能把消息正文覆盖成空串；
      // 否则密钥恢复后也无法重新解密，消息永久空白。
      decryptIncoming(
        convId,
        newMsg.content,
        (plain) => {
          applyPlainToMessage(newMsg, plain, true)
          const c2 = convById(convId)
          if (c2 && c2.lastMessageId === frame.id) {
            c2.lastMessagePreview = isCipher(plain) ? '' : plain
            c2.lastMessageType = isCipher(plain) ? 'encrypted' : frame.msgType
          }
        },
        newMsg.content,
        { dedupeKey: newMsg.id > 0 ? String(newMsg.id) : newMsg.clientMsgId },
      )
    }

    const conv = convById(convId)
    // 只有「当前会话 + 页面可见 + 用户贴着最新消息」才自动已读：
    // 后台标签页或正在上翻历史时把红点清掉，等于把没看过的消息当已读
    const autoRead =
      convId === currentConvId.value &&
      !autoReadPaused.value &&
      document.visibilityState === 'visible'
    if (conv) {
      conv.lastMessageId = frame.id
      conv.lastMessageAt = frame.createdAt
      conv.lastMessagePreview = incomingCipher ? '' : frame.content
      // 类型必须同步：列表预览靠 lastMessageType 把图片/语音/视频换占位文案，
      // 漏更新会在收到媒体消息后短暂显示一串 /uploads/... 地址
      conv.lastMessageType = incomingCipher ? 'encrypted' : frame.msgType
      if (!autoRead) conv.unreadCount += 1
      reorderConversation(convId)
      // 单聊：收到即回送达回执，发送方据此显示「已送达」
      if (conv.type === 1) sendFrame({ type: 'delivered', messageId: frame.id })
    }
    if (autoRead) markRead(convId)
  }

  // ===== 清空（登出/被踢） =====

  function reset() {
    messageCacheQueue.reset()
    void clearMessageCache()
    cancelPendingDecrypts()
    useE2EEStore().resetRuntime()
    useAgentsStore().reset()
    conversations.value = []
    orderedConversations.value = []
    currentConvId.value = null
    filter.value = 'all'
    editingMessage.value = null
    for (const k of Object.keys(messagesByConv)) delete messagesByConv[Number(k)]
    msgIdx.clear()
    msgByClient.clear()
    maxIdByConv.clear()
    convIdx.clear()
    convListTick.value++
    for (const k of Object.keys(agentStreams)) delete agentStreams[Number(k)]
    for (const k of Object.keys(agentApprovals)) delete agentApprovals[Number(k)]
    agentStreamSeq.clear()
    agentStreamByClient.clear()
    streamTick.value = 0
    for (const k of Object.keys(hasMoreByConv)) delete hasMoreByConv[Number(k)]
    for (const k of Object.keys(loadedFirstPageByConv)) delete loadedFirstPageByConv[Number(k)]
    for (const k of Object.keys(typingByConv)) delete typingByConv[Number(k)]
    for (const k of Object.keys(readByConv)) delete readByConv[Number(k)]
    for (const k of Object.keys(drafts)) delete drafts[Number(k)]
    for (const t of pendingTimers.values()) clearTimeout(t)
    pendingTimers.clear()
    for (const t of readDebounce.values()) clearTimeout(t)
    readDebounce.clear()
    for (const t of draftTimers.values()) clearTimeout(t)
    draftTimers.clear()
    pendingDrafts.clear()
    lastReportedReadByConv.clear()
  }

  return {
    conversations,
    orderedConversations,
    convById,
    currentConvId,
    currentConv,
    setDraft,
    setExternalDraft,
    draftRevision,
    flushDraft,
    draftOf,
    replyTarget,
    pendingJumpId,
    editingMessage,
    setEditingMessage,
    setReplyTarget,
    pinnedIds,
    isPinned,
    isMuted,
    setPrefs,
    isArchived,
    togglePin,
    toggleMute,
    toggleArchive,
    removeConversation,
    clearConversation,
    membersByConv,
    loadMembers,
    memberNickname,
    convChangeTick,
    currentMessages,
    loadingMessages,
    hasMoreByConv,
    typingByConv,
    readByConv,
    loadConversations,
    upsertConversation,
    applyUserProfile,
    openConversation,
    openConversationAtMessage,
    loadMore,
    resync,
    filter,
    setFilter,
    markRead,
    setAutoReadPaused,
    sendText,
    sendMedia,
    sendCard,
    sendAgent,
    sendAgentLocal,
    cancelAgent,
    approveAgent,
    pendingApprovalFor,
    agentApprovals,
    agentStreams,
    streamTick,
    forwardMessage,
    resend,
    markSendFailed,
    sendTyping,
    recallMessage,
    editMessage,
    toggleReaction,
    removeMessageLocal,
    bindSender,
    searchLocalEncryptedMessages,
    handleServerFrame,
    reset,
  }
})

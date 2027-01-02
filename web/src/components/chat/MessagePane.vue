<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, watch } from 'vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { DynamicScroller, DynamicScrollerItem } from 'vue-virtual-scroller'
import 'vue-virtual-scroller/dist/vue-virtual-scroller.css'
import { ArrowLeftIcon, ChatIcon } from '@/components/ui/icons'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import MessageComposer from './MessageComposer.vue'
import ContextMenu, { type ContextMenuItem } from '@/components/common/ContextMenu.vue'
import { pluginHost, whenPluginHost } from '@/composables/pluginHostLazy'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatHm } from '@/composables/format'
import { copyText } from '@/composables/clipboard'
import { downloadFile } from '@/composables/download'
import { AVATAR_FALLBACK_COLOR, GROUP_AVATAR_COLOR, UNKNOWN_AVATAR_COLOR } from '@/config/avatar'
import { convApi, moderationApi } from '@/api'
import { useAuthStore } from '@/stores/auth'
import { useSiteStore } from '@/stores/site'
import { useConversationsStore } from '@/stores/conversations'
import { useFavoritesStore } from '@/stores/favorites'
import MessageRow from './MessageRow.vue'
import { messageRowKey, type MessageRowCtx } from './messageRowContext'
import { buildMergeCard, MERGE_MAX_ITEMS } from './mergeCard'
import { canRecallMessage, recallNoticeDeadline } from '@/lib/messageRules'
import { DisplayItemBuilder } from './displayItems'
import { ensureRendered } from './pluginRenders'
import { useLayoutStore } from '@/stores/layout'
import { useGroupCallStore } from '@/stores/groupCall'
import { usePrefsStore } from '@/stores/prefs'
import { useWsStore } from '@/stores/ws'
import type { Conversation, Message } from '@/types/proto'

const auth = useAuthStore()
const convStore = useConversationsStore()
const favorites = useFavoritesStore()
const layout = useLayoutStore()
const prefs = usePrefsStore()

/** 图片灯箱只在点开预览时使用，按需加载，不让所有聊天首屏为它买单 */
const ImageLightbox = defineAsyncComponent(() => import('@/components/common/ImageLightbox.vue'))
const ws = useWsStore()
const siteStore = useSiteStore()
const { t, te } = useAppI18n()

const scrollerRef = ref<{ $el: HTMLElement } | null>(null)
const stickToBottom = ref(true)
/** 上翻历史期间收到的新消息数（仅用于「N 条新消息」提示，不参与未读计算） */
const unseenCount = ref(0)

const conv = computed(() => convStore.currentConv)
const groupCallStore = useGroupCallStore()
// 当前会话正在群语音通话中的成员数（0 表示没有群通话，不显示横幅）。
const groupCallBannerCount = computed(() =>
  conv.value && groupCallStore.active && groupCallStore.activeConvId === conv.value.id
    ? groupCallStore.activeMemberCount
    : 0,
)
const messages = computed(() => convStore.currentMessages)

// ===== 撤回提示 =====
//
// 撤回后先显示「XXX 撤回了一条消息」，满 3 分钟把整条提示从聊天记录移除。
// 撤回时间由服务端下发并落库（recalledAt），跨刷新/跨设备一致；
// 历史遗留的撤回消息没有时间信息，按「已过期」处理（不再显示）。
// 撤回提示下线与「正在输入」过期分别用独立 tick：打字过期频繁，
// 不应连带重建整份 displayItems 并触发虚拟列表 diff。
const recallTick = ref(Date.now())
let recallTimer: ReturnType<typeof setTimeout> | undefined

// 精确调度到最近的到期时刻，不做每秒轮询（有 2000 条历史的会话也不该空转）。
// recallTick 到期后 computed 重算，提示随之下线。
// 用 Date.now() 而不是 recallVisible()：后者读 recallTick，会让本 watcher 在
// 到期回调里再次触发、反复重排定时器；这里只需「仍未到期的最小 deadline」。
watch(
  () => {
    const now = Date.now()
    let min = 0
    for (const m of messages.value) {
      const dl = recallNoticeDeadline(m)
      if (dl <= now) continue
      if (min === 0 || dl < min) min = dl
    }
    return min
  },
  (deadline) => {
    clearTimeout(recallTimer)
    if (!deadline) return
    recallTimer = setTimeout(
      () => {
        recallTick.value = Date.now()
      },
      Math.max(50, deadline - Date.now() + 30),
    )
  },
  { immediate: true },
)

const displayItemBuilder = new DisplayItemBuilder()
const displayItems = computed(() =>
  displayItemBuilder.build(
    messages.value,
    recallTick.value,
    t('message.today'),
    t('message.yesterday'),
  ),
)

// ===== 滚动 =====

/**
 * 滚动事件 rAF 节流：一帧内多次 scroll 合并为一次布局读取，
 * 避免高频 scrollTop/clientHeight/scrollHeight 触发强制同步布局。
 */
let scrollRaf = 0
function onScroll() {
  if (scrollRaf) return
  scrollRaf = requestAnimationFrame(() => {
    scrollRaf = 0
    const el = scrollerRef.value?.$el as HTMLElement | undefined
    if (!el) return
    const atBottom = el.scrollTop + el.clientHeight >= el.scrollHeight - 80
    stickToBottom.value = atBottom
    // 回到末尾即视为已看过这些新消息；未读数由 markRead 统一走服务端
    if (atBottom) unseenCount.value = 0
    if (el.scrollTop < 40 && conv.value && convStore.hasMoreByConv[conv.value.id] && !convStore.loadingMessages) {
      void convStore.loadMore(conv.value.id)
    }
  })
}

/** 回到底部：清掉提示、恢复自动已读，并等虚拟列表实测高度后滚到底 */
function jumpToBottom() {
  unseenCount.value = 0
  stickToBottom.value = true
  convStore.setAutoReadPaused(false)
  if (conv.value) convStore.markRead(conv.value.id)
  scrollToBottom()
}

// 同一 tick 里连续到达多条消息时，只保留最后一次贴底请求；否则每条消息
// 都会排一次 nextTick + 两帧校正，10 条突发就是 30 次 scrollHeight/scrollTop
// 布局读写。token 用于切会话/卸载时丢弃已经过期的校正链。
let scrollToken = 0
let scrollScheduled = false

function scrollToBottom() {
  if (scrollScheduled) return
  scrollScheduled = true
  const token = ++scrollToken
  const pin = () => {
    const el = scrollerRef.value?.$el as HTMLElement | undefined
    if (el) el.scrollTop = el.scrollHeight
  }
  void nextTick(() => {
    if (token !== scrollToken) return
    scrollScheduled = false
    pin()
    // DynamicScroller 先按 min-item-size 估算、之后才实测真实高度，
    // 首帧的 scrollHeight 会偏小 —— 只滚一次常常停在历史中段，补两帧校正
    requestAnimationFrame(() => {
      if (token !== scrollToken) return
      pin()
      requestAnimationFrame(() => {
        if (token !== scrollToken) return
        pin()
      })
    })
  })
}

function cancelScrollToBottom() {
  scrollToken += 1
  scrollScheduled = false
}

// 用「最后一条已落库消息 id」判断新消息：上翻加载历史是前置插入，末条 id 不变，
// 不会被误算成新消息；id 回退（切会话 / 清空）同样不计数。
const lastMessageId = computed(() => {
  const list = messages.value
  for (let i = list.length - 1; i >= 0; i -= 1) {
    const m = list[i]
    if (m && m.id > 0) return m.id
  }
  return 0
})

watch(lastMessageId, (id, prev) => {
  if (id === prev) return
  const last = messages.value[messages.value.length - 1]
  // 切会话时新旧会话的末条 id 可能恰好变大，先确认属于当前会话
  if (!last || last.conversationId !== conv.value?.id) return
  // 清空 / 切换导致回退：交给会话 watcher 重置
  if (id < prev) return

  // 自己发的消息：即使正在上翻历史也跳回底部，否则发出去的内容看不见
  if (last.senderId === auth.user?.id) {
    unseenCount.value = 0
    stickToBottom.value = true
    scrollToBottom()
    return
  }
  if (stickToBottom.value) {
    unseenCount.value = 0
    scrollToBottom()
    return
  }
  unseenCount.value = Math.min(999, unseenCount.value + 1)
})

// 贴在底部 = 用户在读最新消息；上翻历史时暂停自动已读，回到末尾再补偿
watch(
  stickToBottom,
  (atBottom) => {
    convStore.setAutoReadPaused(!atBottom)
    if (atBottom && conv.value) convStore.markRead(conv.value.id)
  },
  { immediate: true },
)

watch(
  () => conv.value?.id,
  (id) => {
    stickToBottom.value = true
    unseenCount.value = 0
    scrollToBottom()
    if (id !== undefined) void whenPluginHost().then((h) => h?.notifyConvOpen(id))
  },
  { immediate: true },
)

/** 离开末尾就显示入口；有新消息时显示条数，否则只是「回到底部」 */
const showJumpToBottom = computed(() => !!conv.value && !stickToBottom.value)
const jumpLabel = computed(() => {
  if (unseenCount.value <= 0) return t('message.backToBottom')
  if (unseenCount.value > 99) return t('message.newMessagesMany')
  return t('message.newMessages', { n: unseenCount.value })
})

/** 从后台标签页切回：此时才把当前会话的新消息标为已读 */
function onVisibilityChange() {
  if (document.visibilityState !== 'visible') return
  if (stickToBottom.value && conv.value) convStore.markRead(conv.value.id)
}

/** Ctrl/Cmd+F：打开详情面板并聚焦「搜索聊天记录」（搜索入口在 DetailPanel） */
function onPaneKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'f' && conv.value) {
    e.preventDefault()
    // 抽屉形态且收起时先展开（不要用 toggle，避免已展开时被关掉）
    if (layout.panes.detail.drawer && !layout.opened.detail) layout.open('detail')
    layout.requestDetailSearch()
    return
  }
  // Esc 关闭转发选择框 / 举报浮层：它们盖在最上层且原来不响应键盘，键盘用户会被困住
  if (e.key === 'Escape' && (forwardSource.value || mergeSourceIds.value)) {
    e.preventDefault()
    closeForwardPicker()
    return
  }
  if (e.key === 'Escape' && reportTarget.value) {
    e.preventDefault()
    reportTarget.value = null
  }
}

onMounted(() => {
  scrollToBottom()
  window.addEventListener('keydown', onPaneKeydown)
  document.addEventListener('visibilitychange', onVisibilityChange)
})

// ===== 群成员昵称缓存 =====
//
// 组件按会话重建（ChatLayout 上带 :key），所以缓存天然按会话隔离；
// 额外加一个失败标记：接口 5xx 时不要在每次渲染里反复重打 members 接口。

const memberNameCache = reactive<Record<number, string>>({})
let memberNamesFailed = false
/** 我在当前群的角色（判断是否显示「删除违规消息」）；单聊为空 */
const myGroupRole = ref('')

/** 站点管理员或当前群群主/管理员可删除违规消息 */
const canModerate = computed(() => {
  if (auth.user?.role === 'admin') return true
  return conv.value?.type === 2 && (myGroupRole.value === 'owner' || myGroupRole.value === 'admin')
})

let memberNamesLoading = false

watch(
  () => conv.value?.id,
  (id) => {
    myGroupRole.value = ''
    if (id === undefined || conv.value?.type !== 2) return
    void loadMemberNames()
  },
  { immediate: true },
)

function memberName(userId: number): string {
  if (memberNameCache[userId]) return memberNameCache[userId]
  // 失败过就不再随渲染重试，避免接口挂掉时每帧打一次请求
  if (!memberNamesFailed) void loadMemberNames()
  return t('message.userFallback', { n: userId })
}

async function loadMemberNames() {
  if (memberNamesLoading || !conv.value || memberNamesFailed) return
  memberNamesLoading = true
  try {
    // 复用 store 的成员缓存（自带 in-flight 去重）：
    // 同一份 /conversations/:id/members 原来会被输入区 @ 选人、详情面板和这里各拉一次
    const members = await convStore.loadMembers(conv.value.id)
    if (!members.length) {
      memberNamesFailed = true
      return
    }
    for (const m of members) {
      memberNameCache[m.userId] = m.user.nickname
      if (m.userId === auth.user?.id) myGroupRole.value = m.role
    }
  } catch {
    memberNamesFailed = true
  } finally {
    memberNamesLoading = false
  }
}

// 群主转让 / 被降级只发 conv_change(meta)，不会换会话：
// 这里主动刷新一次角色与昵称，否则右键菜单里的「删除违规消息」会一直按旧角色显示
watch(
  () => convStore.convChangeTick,
  () => {
    const c = conv.value
    if (!c || c.type !== 2) return
    memberNamesFailed = false
    for (const k of Object.keys(memberNameCache)) delete memberNameCache[Number(k)]
    void convStore
      .loadMembers(c.id, true)
      .then((members) => {
        for (const m of members) {
          memberNameCache[m.userId] = m.user.nickname
          if (m.userId === auth.user?.id) myGroupRole.value = m.role
        }
      })
      // 成员刷新失败不影响消息展示，但必须吞掉 rejection，否则控制台出现未处理异常
      .catch(() => undefined)
  },
)

// ===== 撤回 =====

function canRecall(m: Message): boolean {
  return canRecallMessage(m, auth.user?.id, siteStore.config.recallMinutes)
}

function recall(m: Message) {
  convStore.recallMessage(m.id)
  void MessagePlugin.success(t('message.recallOk'))
}

// ===== 编辑 =====

const EDIT_WINDOW = 5 * 60 * 1000

function canEdit(m: Message): boolean {
  if (m.isRecalled || m.senderId !== auth.user?.id || m.msgType !== 'text' || m.id <= 0) return false
  if (m.pending || m.failed) return false
  return Date.now() - new Date(m.createdAt).getTime() < EDIT_WINDOW
}

function startEdit(m: Message) {
  convStore.setReplyTarget(null)
  convStore.setEditingMessage(m)
}

// ===== 表情回应 =====

const reactionPicker = ref(0)

function toggleReactionPicker(messageId: number) {
  reactionPicker.value = reactionPicker.value === messageId ? 0 : messageId
}

function hasMine(m: Message, emoji: string): boolean {
  return (m.reactions ?? []).some((r) => r.emoji === emoji && r.mine)
}

function react(m: Message, emoji: string) {
  reactionPicker.value = 0
  convStore.toggleReaction(m.id, emoji, hasMine(m, emoji))
}

// 切换会话时收起表情选择器
watch(
  () => conv.value?.id,
  () => {
    reactionPicker.value = 0
  },
)

// ===== 群公告 =====
const announceOpen = ref(false)

/** 「谁 · 什么时候」：时间缺失时只显示发布者，避免 Invalid Date */
const announceMeta = computed(() => {
  const c = conv.value
  if (!c) return ''
  const who = c.announcementBy || ''
  if (!c.announcementAt) return who
  const d = new Date(c.announcementAt)
  // 日期随界面语言变化：中文「11月28日」、英文「11/28」，不再写死中文
  const day = new Intl.DateTimeFormat(prefs.lang, { month: 'numeric', day: 'numeric' }).format(d)
  return `${who} | ${day} ${formatHm(c.announcementAt)}`
})

// ===== 多选 / 合并转发 =====

const selectMode = ref(false)
const selectedIds = ref<number[]>([])
/** 非 null 时表示正在为「合并转发」选择目标会话 */
const mergeSourceIds = ref<number[] | null>(null)

const MAX_MERGE = MERGE_MAX_ITEMS

function enterSelect(m: Message) {
  selectMode.value = true
  selectedIds.value = m.id > 0 ? [m.id] : []
}

function exitSelect() {
  selectMode.value = false
  selectedIds.value = []
}

function toggleSelect(m: Message) {
  if (m.id <= 0) return
  const i = selectedIds.value.indexOf(m.id)
  if (i >= 0) {
    selectedIds.value.splice(i, 1)
    return
  }
  // 合并转发有 20 条上限：超了必须当场拒绝，否则会静默丢掉后面的消息
  if (selectedIds.value.length >= MAX_MERGE) {
    void MessagePlugin.warning(t('message.mergeLimit', { max: MAX_MERGE }))
    return
  }
  selectedIds.value.push(m.id)
}

function isSelected(m: Message): boolean {
  return selectedIds.value.includes(m.id)
}

/** 媒体消息在多选模式下点击=选中，否则维持原来的预览行为 */
function onMediaClick(m: Message, e?: MouseEvent) {
  if (selectMode.value) {
    // 外层消息行也有「多选时点击=选中」的处理：不阻止冒泡会选中再取消，
    // 表现为图片/表情在多选模式下永远选不上
    e?.stopPropagation()
    toggleSelect(m)
    return
  }
  previewSrc.value = m.content
}

/** 合并转发的卡片标题：带上来源会话名，收到的人一眼知道这堆记录来自哪里 */
function mergeCardTitle(): string {
  return conv.value ? convLabel(conv.value) : t('message.mergeForward')
}

/** 各类型在卡片里的占位文案（媒体不塞 URL，避免把 /uploads/ 地址发出去） */
const cardLabels = () => ({
  image: t('message.quoteImage'),
  audio: t('message.quoteAudio'),
  sticker: t('message.quoteSticker'),
  video: t('message.quoteVideo'),
  card: t('message.quoteCard'),
  unknown: t('message.unknownType'),
})

function startMergeForward() {
  if (!selectedIds.value.length) return
  mergeSourceIds.value = [...selectedIds.value]
}

function doMergeForward(convId: number) {
  const ids = mergeSourceIds.value
  if (!ids) return
  const picked = messages.value.filter((m) => ids.includes(m.id))
  // 选中之后原消息可能被撤回：撤回的内容不能再转发出去
  const msgs = picked.filter((m) => !m.isRecalled)
  if (!msgs.length) {
    mergeSourceIds.value = null
    void MessagePlugin.warning(t('message.forwardRecalled'))
    return
  }
  const skipped = picked.length - msgs.length
  const payload = buildMergeCard(msgs, {
    title: mergeCardTitle(),
    senderName,
    labels: cardLabels(),
  })
  if (!payload) {
    // 没有可转发内容，或即使把每条摘要压到最短仍超过帧预算
    void MessagePlugin.warning(t('message.mergeTooLong', { max: siteStore.config.maxMessageLength }))
    return
  }
  convStore.sendCard(convId, payload)
  mergeSourceIds.value = null
  exitSelect()
  if (skipped > 0) void MessagePlugin.info(t('message.mergeSkippedRecalled', { n: skipped }))
  void MessagePlugin.success(t('message.forwardOk'))
}

/** 目标会话选择框的点击：普通转发与合并转发共用 */
function pickForwardTarget(convId: number) {
  if (mergeSourceIds.value) doMergeForward(convId)
  else doForward(convId)
}

function closeForwardPicker() {
  forwardSource.value = null
  mergeSourceIds.value = null
}

// ===== 转发 =====

/** 待选择目标会话的消息；非 null 时弹出会话选择框 */
const forwardSource = ref<Message | null>(null)
const forwardPanelRef = ref<HTMLElement | null>(null)

// 浮层打开时把焦点移入：否则键盘用户要 Tab 穿过多层节点才能真正选目标
watch(
  () => forwardSource.value || mergeSourceIds.value,
  (open) => {
    if (open) void nextTick(() => forwardPanelRef.value?.focus())
  },
)

const forwardTargets = computed(() =>
  // type=3 是系统公告会话，不能往里转发
  convStore.conversations.filter((c) => c.type !== 3),
)

/** 禁止选择的目标会话：普通转发不能发回原会话；合并转发同理 */
const forwardDisabledId = computed(() =>
  mergeSourceIds.value ? conv.value?.id : forwardSource.value?.conversationId,
)

function convLabel(c: Conversation): string {
  return c.name || c.peer?.nickname || t('message.forwardUnknownConv')
}

function doForward(convId: number) {
  const m = forwardSource.value
  if (!m) return
  // 选择目标会话期间原消息可能被撤回：发之前再判一次，别把撤回内容发出去
  if (m.isRecalled) {
    forwardSource.value = null
    void MessagePlugin.warning(t('message.forwardRecalled'))
    return
  }
  const ok = convStore.forwardMessage(convId, m)
  forwardSource.value = null
  if (ok) void MessagePlugin.success(t('message.forwardOk'))
  else void MessagePlugin.error(t('message.forwardSameConv'))
}

// ===== @ 高亮 =====

/** 被点中的引用目标，短暂高亮一下，否则跳过去也找不到是哪条 */
const flashId = ref(0)
let flashTimer: ReturnType<typeof setTimeout> | undefined

function jumpToMessage(id: number) {
  const idx = displayItems.value.findIndex((it) => it.kind === 'msg' && it.msg?.id === id)
  if (idx < 0) return
  const sc = scrollerRef.value as unknown as { scrollToItem?: (i: number) => void } | null
  sc?.scrollToItem?.(idx)
  flashId.value = id
  clearTimeout(flashTimer)
  flashTimer = setTimeout(() => {
    if (flashId.value === id) flashId.value = 0
  }, 1200)
}

// 搜索结果跨会话跳转：消息页加载到位后滚动并高亮
let jumpTimer: number | undefined
watch(
  [() => convStore.pendingJumpId, () => displayItems.value.length],
  () => {
    const id = convStore.pendingJumpId
    if (!id) {
      window.clearTimeout(jumpTimer)
      return
    }
    if (displayItems.value.some((it) => it.kind === 'msg' && it.msg?.id === id)) {
      window.clearTimeout(jumpTimer)
      void nextTick(() => {
        jumpToMessage(id)
        convStore.pendingJumpId = null
      })
      return
    }
    // 兜底：目标消息可能已被移除（撤回过期/被删），等不到就清掉标记，
    // 否则残留的 pendingJumpId 会让下一次跳转带着脏状态
    window.clearTimeout(jumpTimer)
    jumpTimer = window.setTimeout(() => {
      if (convStore.pendingJumpId === id) convStore.pendingJumpId = null
    }, 1500)
  },
)

// ===== 图片预览（灯箱）=====

const previewSrc = ref('')

function onPreviewKey(e: KeyboardEvent) {
  if (e.key === 'Escape') previewSrc.value = ''
}

watch(previewSrc, (v) => {
  if (v) window.addEventListener('keydown', onPreviewKey)
  else window.removeEventListener('keydown', onPreviewKey)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onPreviewKey)
  window.removeEventListener('keydown', onPaneKeydown)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  // 离开聊天页时恢复自动已读，避免这个开关一直挂在 store 上影响别的入口
  convStore.setAutoReadPaused(false)
  clearTimeout(recallTimer)
  clearTimeout(typingTimer)
  clearTimeout(flashTimer)
  window.clearTimeout(jumpTimer)
  if (scrollRaf) cancelAnimationFrame(scrollRaf)
  cancelScrollToBottom()
})

// ===== 消息右键菜单 =====

const menuVisible = ref(false)
const menuX = ref(0)
const menuY = ref(0)
const menuTarget = ref<Message | null>(null)

/** 已撤回、尚未落库（pending）的消息不弹菜单：没有可执行的操作 */
function openMenu(e: MouseEvent, m: Message) {
  if (m.isRecalled || m.id <= 0) return
  imageTarget.value = null
  menuTarget.value = m
  menuX.value = e.clientX
  menuY.value = e.clientY
  menuVisible.value = true
}

/** 图片右键菜单：与消息菜单共用一套定位状态，只是条目不同 */
const imageTarget = ref<Message | null>(null)

function openImageMenu(e: MouseEvent, m: Message) {
  imageTarget.value = m
  // 图片菜单也复用消息的通用操作（引用 / 转发 / 收藏 / 撤回 / 删除），
  // 所以 menuTarget 必须一起设置，否则这些项点了没有目标
  menuTarget.value = m
  menuX.value = e.clientX
  menuY.value = e.clientY
  menuVisible.value = true
}

async function saveImage(m: Message) {
  // 原始文件名由图片消息的 URL 决定，这里给一个带扩展名的默认名
  const ext = /\.(\w{2,5})(?:\?|$)/.exec(m.content)?.[1] ?? 'png'
  const outcome = await downloadFile(m.content, { fileName: `image-${m.id}.${ext}` })
  if (outcome === 'ok') void MessagePlugin.success(t('message.saveImageOk'))
  else if (outcome === 'fallback') void MessagePlugin.warning(t('message.downloadFallback'))
  else if (outcome === 'failed') void MessagePlugin.error(t('message.saveImageFailed'))
  // busy：同一张图正在下载，忽略这次点击
}

/**
 * 消息的通用操作项（文本 / 图片 / 表情共用）。
 *
 * 抽出来是因为图片菜单原来只有「查看大图 / 保存图片 / 收藏」，
 * 而引用、转发、撤回、删除在图片上同样需要——两处各写一遍必然分叉。
 * dividerFirst：图片菜单前面还有专属项，第一项要加分隔线。
 */
function commonActions(m: Message, dividerFirst: boolean): ContextMenuItem[] {
  const items: ContextMenuItem[] = []
  const markDivider = () => {
    if (dividerFirst && items.length === 0) return true
    return false
  }

  // 撤回提示、未落库的乐观消息不参与引用 / 转发 / 删除
  const actionable = !m.isRecalled && m.id > 0
  if (actionable) {
    items.push({ key: 'quote', label: t('message.quote'), dividerBefore: markDivider() })
    items.push({ key: 'forward', label: t('message.forward') })
    if (canEdit(m)) items.push({ key: 'edit', label: t('message.edit') })
  }
  items.push({
    key: 'favorite',
    label: favorites.isFavorited(m.id) ? t('message.unfavorite') : t('message.favorite'),
    dividerBefore: markDivider(),
  })
  if (canRecall(m)) {
    items.push({
      key: 'recall',
      label: t('message.recall'),
      danger: true,
      dividerBefore: items.length > 0,
    })
  }
  if (actionable) {
    items.push({ key: 'select', label: t('message.select'), dividerBefore: true })
    items.push({ key: 'delete', label: t('message.delete'), danger: true })
    // 举报他人消息（自己的消息不提供举报入口）
    if (!senderOf(m)) {
      items.push({ key: 'report', label: t('message.report'), danger: true })
    }
    if (canModerate.value) {
      items.push({ key: 'adminDelete', label: t('message.adminDelete'), danger: true })
    }
  }
  return items
}

/** 插件注册的右键菜单项：键前缀区分，回传给对应插件的运行时 */
const PLUGIN_ACTION_PREFIX = 'plug:'

function pluginActionItems(m: Message, dividerFirst: boolean): ContextMenuItem[] {
  if (m.isRecalled || m.id <= 0) return []
  return (pluginHost.value?.pluginActions() ?? []).map((a, i) => ({
    key: `${PLUGIN_ACTION_PREFIX}${a.pluginId}:${a.id}`,
    label: a.label,
    dividerBefore: i === 0 && dividerFirst,
  }))
}

const menuItems = computed<ContextMenuItem[]>(() => {
  const m = menuTarget.value
  if (!m) return []

  // 图片 / 表情：专属项（查看大图、保存）在前，通用操作在后
  if (imageTarget.value) {
    const imageOnly: ContextMenuItem[] = [
      { key: 'imgOpen', label: t('message.openImage') },
      { key: 'imgSave', label: t('message.saveImage') },
    ]
    // 还没落库的消息（上传中）没有可操作的通用项
    if (m.id <= 0) return imageOnly
    return [...imageOnly, ...commonActions(m, true), ...pluginActionItems(m, true)]
  }

  const items: ContextMenuItem[] = []
  if (m.msgType === 'text' && m.content) {
    items.push({ key: 'copy', label: t('message.copy') })
  }
  items.push(...commonActions(m, false))
  items.push(...pluginActionItems(m, true))
  return items
})

async function copyMessage(m: Message) {
  const text = m.content ?? ''
  if (!text) return
  const ok = await copyText(text)
  if (ok) void MessagePlugin.success(t('message.copied'))
  else void MessagePlugin.error(t('message.copyFailed'))
}

function onMenuSelect(key: string) {
  const m = menuTarget.value
  if (!m) return

  // 图片 / 表情专属项（其余键落到下面的通用处理）
  if (imageTarget.value) {
    if (key === 'imgOpen') {
      previewSrc.value = m.content
      return
    }
    if (key === 'imgSave') {
      void saveImage(m)
      return
    }
  }

  // 插件动作：plug:<pluginId>:<actionId>，只投递给该插件
  if (key.startsWith(PLUGIN_ACTION_PREFIX)) {
    const [, pluginId, ...rest] = key.slice(PLUGIN_ACTION_PREFIX.length).split(':')
    void whenPluginHost().then((h) =>
      h?.runMessageAction(Number(pluginId), rest.join(':'), {
        id: m.id,
        conversationId: m.conversationId,
        senderId: m.senderId,
        msgType: m.msgType,
        content: m.content,
        createdAt: m.createdAt,
      }),
    )
    return
  }

  if (key === 'copy') void copyMessage(m)
  if (key === 'quote') convStore.setReplyTarget(m)
  if (key === 'forward') forwardSource.value = m
  if (key === 'edit') startEdit(m)
  if (key === 'recall') recall(m)
  if (key === 'favorite') void toggleFavorite(m)
  if (key === 'delete') confirmDelete(m)
  if (key === 'report') startReport(m)
  if (key === 'adminDelete') confirmAdminDelete(m)
  if (key === 'select') enterSelect(m)
}

// ===== 收藏 / 删除（仅自己） =====

async function toggleFavorite(m: Message) {
  try {
    if (favorites.isFavorited(m.id)) {
      await favorites.remove(m.id)
      void MessagePlugin.success(t('message.unfavoriteOk'))
    } else {
      await favorites.add(m.id)
      void MessagePlugin.success(t('message.favoriteOk'))
    }
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

function confirmDelete(m: Message) {
  const dialog = DialogPlugin.confirm({
    header: t('message.deleteTitle'),
    body: t('message.deleteBody'),
    confirmBtn: { content: t('message.delete'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await convApi.deleteMessage(m.conversationId, m.id)
        convStore.removeMessageLocal(m.conversationId, m.id)
        // 会话预览与未读可能随之变化，重新拉取列表
        await convStore.loadConversations().catch(() => undefined)
        void MessagePlugin.success(t('message.deleteOk'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

// ===== 举报 / 管理员删除违规消息 =====

const reportTarget = ref<Message | null>(null)
const reportReason = ref('')
const reporting = ref(false)

function startReport(m: Message) {
  reportTarget.value = m
  reportReason.value = ''
}

async function submitReport() {
  const m = reportTarget.value
  if (!m) return
  const reason = reportReason.value.trim()
  if (!reason) {
    void MessagePlugin.warning(t('message.reportReasonEmpty'))
    return
  }
  reporting.value = true
  try {
    const r = await moderationApi.report(m.id, reason)
    void MessagePlugin.success(r.duplicate ? t('message.reportDuplicate') : t('message.reportOk'))
    reportTarget.value = null
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    reporting.value = false
  }
}

function confirmAdminDelete(m: Message) {
  const dialog = DialogPlugin.confirm({
    header: t('message.adminDeleteTitle'),
    body: t('message.adminDeleteBody'),
    confirmBtn: { content: t('message.adminDelete'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await moderationApi.adminDelete(m.id)
        convStore.removeMessageLocal(m.conversationId, m.id)
        await convStore.loadConversations().catch(() => undefined)
        void MessagePlugin.success(t('message.adminDeleteOk'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

// ===== 已读回执（单聊） =====

const peerReadUpTo = computed(() => {
  const c = conv.value
  if (!c || c.type !== 1 || !c.peer) return 0
  return convStore.readByConv[c.id]?.[c.peer.id] ?? 0
})

/** 单聊消息状态：发送中 → 已发送 → 已送达 → 已读 */
function messageStatus(m: Message): string {
  if (m.failed) return t('message.sendFailed')
  if (m.pending) return t('message.sending')
  if (peerReadUpTo.value >= m.id) return t('message.read')
  if (m.deliveredAt) return t('message.delivered')
  return t('message.sent')
}


// ===== 正在输入 =====

const typingTick = ref(Date.now())
const typingNames = computed(() => {
  const c = conv.value
  if (!c) return []
  const map = convStore.typingByConv[c.id] ?? {}
  // 过滤要用 typingTick 而非裸 Date.now()：后者不是响应式依赖，
  // 对方停止输入 3 秒后提示不会随时间下线，会一直残留到切会话
  const now = typingTick.value
  return Object.entries(map)
    .filter(([, expiry]) => expiry > now)
    .map(([userId]) => (c.type === 1 ? (c.peer?.nickname ?? '') : memberName(Number(userId))))
})

// typing 条目只有 3 秒有效期，store 写入后没有到期回调：与撤回提示同一机制，
// 精确调度到最近的过期时刻 bump typingTick，让 typingNames 重算下线，不做每秒轮询。
// 只调度仍然有效的过期时刻，避免对 store 里从未清理的已过期条目空转。
let typingTimer: ReturnType<typeof setTimeout> | undefined
watch(
  () => {
    const now = typingTick.value // 依赖 tick：到期 bump 后重排下一个过期时刻
    const map = conv.value ? convStore.typingByConv[conv.value.id] : undefined
    const deadlines = Object.values(map ?? {}).filter((expiry) => expiry > now)
    return deadlines.length ? Math.min(...deadlines) : 0
  },
  (deadline) => {
    clearTimeout(typingTimer)
    if (!deadline) return
    typingTimer = setTimeout(
      () => {
        typingTick.value = Date.now()
      },
      Math.max(50, deadline - Date.now() + 30),
    )
  },
  { immediate: true },
)

// ===== 自定义消息类型：插件渲染（§8.2） =====
// renderedMap / ensureRendered / isRenderedOk / renderedNodes 已抽到 ./pluginRenders
// （MessageRow 与本组件共用；消息 id 全局唯一，模块级单例与原每面板 Map 等价）

// 新消息只会追加在尾部：append-only 时只扫新增段，避免每条消息 O(n) 全量重扫；
// 其他变化（撤回移除/切会话重建）退回全量扫——ensureRendered 内部有
// renderedMap 幂等护栏，重扫只是 Map 查询，不会重复请求渲染。
watch(
  displayItems,
  (items, prev) => {
    const appendOnly =
      !!prev && prev.length > 0 && items.length > prev.length && items[0]?.key === prev[0]?.key
    const start = appendOnly ? prev.length : 0
    for (let i = start; i < items.length; i++) {
      const it = items[i]
      if (it && it.kind === 'msg' && it.msg) ensureRendered(it.msg)
    }
  },
  { immediate: true },
)

const senderOf = (m: Message) => m.senderId === auth.user?.id
const isAgentMsg = (m: Message) => m.senderKind === 'agent'
const senderAvatarColor = (m: Message) => {
  if (isAgentMsg(m)) return m.senderAgentAvatarColor || AVATAR_FALLBACK_COLOR
  if (senderOf(m)) return auth.user?.avatarColor || AVATAR_FALLBACK_COLOR
  const c = conv.value
  if (c?.type === 1 && c.peer?.id === m.senderId) return c.peer.avatarColor
  return UNKNOWN_AVATAR_COLOR
}

/** 对方自定义头像（单聊取 peer；群聊成员头像由详情面板展示）；Agent 无图片头像 */
const senderAvatar = (m: Message) => {
  if (isAgentMsg(m)) return ''
  if (senderOf(m)) return auth.user?.avatarThumb || auth.user?.avatar || ''
  const c = conv.value
  if (c?.type === 1 && c.peer?.id === m.senderId) return c.peer.avatarThumb || c.peer.avatar || ''
  return ''
}

/** 头像下的名字：自己用昵称，单聊用对方昵称，群聊查成员表，Agent 用发送时快照 */
const senderName = (m: Message) => {
  if (isAgentMsg(m)) return m.senderAgentName || 'Agent'
  if (senderOf(m)) return auth.user?.nickname || auth.user?.username || '?'
  if (conv.value?.type === 1) return conv.value.peer?.nickname ?? '?'
  return memberName(m.senderId)
}

function cancelAgent(m: Message) {
  if (!m.agentRunId) return
  convStore.cancelAgent(m.conversationId, m.agentRunId)
}

// Agent 增量不会改变临时消息 id，lastMessageId 的 watcher 不会触发；
// 这里单独跟随 streamTick，用户贴底阅读时保持自动滚动。
watch(
  () => convStore.streamTick,
  () => {
    if (stickToBottom.value && conv.value) scrollToBottom()
  },
)

// 行组件宿主上下文：函数引用稳定，内部读到的响应式状态（成员昵称缓存、
// 已读游标、conv.peer）在行组件自己的渲染作用域里跟踪
provide(messageRowKey, {
  senderName,
  senderAvatar,
  senderAvatarColor,
  memberName,
  messageStatus,
  recall,
  react,
  toggleReactionPicker,
  jumpToMessage,
  onMediaClick,
  openMenu,
  openImageMenu,
  toggleSelect,
  cancelAgent,
} satisfies MessageRowCtx)
</script>

<template>
  <section class="mc-msgpane">
    <header class="mc-msgpane__header">
      <UiButton
        class="mc-msgpane__back"
        variant="text"
        shape="square"
        :aria-label="t('message.backToConversations')"
        @click="convStore.currentConvId = null"
      >
        <template #icon><ArrowLeftIcon /></template>
      </UiButton>
      <div v-if="conv" class="mc-msgpane__identity">
        <AvatarBadge
          :name="conv.type === 1 ? (conv.peer?.nickname ?? '?') : (conv.name ?? '#')"
          :src="conv.type === 1 ? conv.peer?.avatar : conv.avatar"
          :color="conv.type === 1 ? (conv.peer?.avatarColor ?? AVATAR_FALLBACK_COLOR) : GROUP_AVATAR_COLOR"
          :online="conv.type === 1 && conv.peer ? ws.onlineUsers.has(conv.peer.id) : false"
          :size="32"
        />
        <div class="mc-msgpane__title">
          <span class="mc-msgpane__name">
            {{ conv.type === 1 ? conv.peer?.nickname : conv.name }}
          </span>
          <span class="text-placeholder mc-msgpane__sub">
            {{
              conv.type === 1
                ? conv.peer && ws.onlineUsers.has(conv.peer.id)
                  ? t('chat.online')
                  : t('chat.offline')
                : t('chat.membersCount', { n: conv.memberCount })
            }}
          </span>
        </div>
      </div>
      <!-- 右上角动作区（通话 / 详情）：占位参与布局，不与标题重叠 -->
      <div v-if="$slots.actions" class="mc-msgpane__actions">
        <slot name="actions" />
      </div>
    </header>

    <!-- 群聊语音通话横幅：正在进行语音通话——N人（仅当前会话正在群通话时显示） -->
    <div v-if="groupCallBannerCount > 0" class="mc-msgpane__groupcall" role="status">
      <span class="mc-msgpane__groupcall-dot" aria-hidden="true" />
      <span>{{ t('call.groupBanner', { n: groupCallBannerCount }) }}</span>
    </div>

    <!-- 群公告：折叠时一行摘要，展开看全文与发布者 -->
    <div
      v-if="conv?.type === 2 && conv.announcement"
      class="mc-announce"
      :class="{ 'is-open': announceOpen }"
    >
      <button
        type="button"
        class="mc-announce__head"
        :aria-label="t('chat.announcement')"
        :aria-expanded="announceOpen"
        @click="announceOpen = !announceOpen"
      >
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <path
            d="M4 10v4a2 2 0 0 0 2 2h1l2.5 4 1.7-1-2-3H16l3 3V5l-3 3H7a3 3 0 0 0-3 2Z"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linejoin="round"
          />
        </svg>
        <span class="mc-announce__label">{{ t('chat.announcement') }}</span>
        <span v-if="!announceOpen" class="mc-announce__preview">{{ conv.announcement }}</span>
        <span class="mc-announce__toggle">
          {{ announceOpen ? t('chat.collapse') : t('chat.expand') }}
        </span>
      </button>
      <div v-if="announceOpen" class="mc-announce__body">
        <p class="mc-announce__text">{{ conv.announcement }}</p>
        <p class="mc-announce__meta text-placeholder">{{ announceMeta }}</p>
      </div>
    </div>

    <!-- 多选工具条：选中后可合并转发 -->
    <div v-if="selectMode" class="mc-selectbar">
      <span class="mc-selectbar__count">
        {{ t('message.selectedCount', { n: selectedIds.length }) }}
      </span>
      <UiButton size="small" variant="text" @click="exitSelect">{{ t('common.cancel') }}</UiButton>
      <UiButton
        size="small"
        theme="primary"
        :disabled="!selectedIds.length"
        @click="startMergeForward"
      >
        {{ t('message.mergeForward') }}
      </UiButton>
    </div>

    <div v-if="conv && (messages.length || convStore.loadingMessages)" class="mc-msgpane__feed">
    <DynamicScroller
      ref="scrollerRef"
      class="mc-msgpane__list"
      :items="displayItems"
      :min-item-size="88"
      key-field="key"
      role="log"
      aria-live="polite"
      aria-relevant="additions"
      @scroll="onScroll"
    >
      <template #before>
        <div v-if="convStore.loadingMessages" class="text-placeholder mc-msgpane__loading">
          {{ t('common.loading') }}
        </div>
        <div v-else-if="!convStore.hasMoreByConv[conv.id]" class="text-placeholder mc-msgpane__loading">
          {{ t('message.noEarlier') }}
        </div>
      </template>

      <template #default="{ item, active }">
        <DynamicScrollerItem
          :item="item"
          :active="active"
        >
          <template v-if="item.kind === 'date'">
            <div class="mc-msgpane__date text-placeholder">{{ item.label }}</div>
          </template>
          <template v-else-if="item.msg">
            <MessageRow
              :msg="item.msg"
              :flash="flashId === item.msg.id"
              :selected="isSelected(item.msg)"
              :select-mode="selectMode"
              :picker-open="reactionPicker === item.msg.id"
              :conv-type="conv?.type ?? 0"
              :peer-read-up-to="peerReadUpTo"
            />
          </template>

        </DynamicScrollerItem>

        </template>
    </DynamicScroller>

      <!-- 上翻历史 / 有新消息：给一个明确的回到底部入口，不打断阅读 -->
      <Transition name="mc-jump">
        <button
          v-if="showJumpToBottom"
          type="button"
          class="mc-msgpane__jump"
          @click="jumpToBottom"
        >
          <span>{{ jumpLabel }}</span>
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M12 5v14m0 0 6-6m-6 6-6-6"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
        </button>
      </Transition>
    </div>

    <!-- 新会话 / 空会话：给一个明确的开始提示，而不是一片空白 -->
    <div v-else-if="conv" class="mc-msgpane__empty">
      <span class="mc-msgpane__empty-icon" aria-hidden="true"><ChatIcon /></span>
      <p>{{ t('message.emptyChat') }}</p>
    </div>

    <!-- typing 提示浮在输入区上方，不占文档流：WS 推送/过期时不再把输入框上下推 22px -->
    <div class="mc-msgpane__composer-slot">
      <div v-if="typingNames.length" class="mc-msgpane__typing text-placeholder">
        {{ t('message.typingOnly', { names: typingNames.join(', ') }) }}
      </div>
      <MessageComposer v-if="conv" />
    </div>

    <!-- 图片放大：挂在虚拟列表之外（放在列表插槽里会按可见项渲染多份）。
         缩放 / 拖动 / 双击 1:1 全在灯箱组件内，这里只管开关与 Esc。 -->
    <Teleport to="body">
      <Transition name="mc-lb">
        <ImageLightbox v-if="previewSrc" :src="previewSrc" @close="previewSrc = ''" />
      </Transition>
    </Teleport>

    <!-- 消息右键菜单 -->
    <ContextMenu
      v-model:visible="menuVisible"
      :x="menuX"
      :y="menuY"
      :items="menuItems"
      @select="onMenuSelect"
    />

    <!-- 转发 / 合并转发：选择目标会话 -->
    <Teleport to="body">
      <div
        v-if="forwardSource || mergeSourceIds"
        class="mc-forward"
        @click.self="closeForwardPicker"
      >
        <div
          ref="forwardPanelRef"
          class="mc-forward__panel"
          role="dialog"
          aria-modal="true"
          tabindex="-1"
        >
          <div class="mc-forward__head">
            <span>{{ mergeSourceIds ? t('message.mergeForward') : t('message.forwardTitle') }}</span>
            <button
              type="button"
              class="mc-forward__close"
              :aria-label="t('common.cancel')"
              @click="closeForwardPicker"
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                <path d="M6 6l12 12M18 6L6 18" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
              </svg>
            </button>
          </div>
          <div class="mc-forward__list">
            <button
              v-for="c in forwardTargets"
              :key="c.id"
              type="button"
              class="mc-forward__item"
              :class="{ 'is-disabled': c.id === forwardDisabledId }"
              :disabled="c.id === forwardDisabledId"
              @click="pickForwardTarget(c.id)"
            >
              <span class="mc-forward__name">{{ convLabel(c) }}</span>
              <span v-if="c.id === forwardDisabledId" class="mc-forward__hint">
                {{ t('message.forwardSameConv') }}
              </span>
            </button>
          </div>
        </div>
      </div>
    </Teleport>

    <!-- 举报消息：填写理由后提交 -->
    <Teleport to="body">
      <div v-if="reportTarget" class="mc-forward" @click.self="reportTarget = null">
        <div class="mc-forward__panel" role="dialog" aria-modal="true">
          <div class="mc-forward__head">
            <span>{{ t('message.reportTitle') }}</span>
            <button
              type="button"
              class="mc-forward__close"
              :aria-label="t('common.cancel')"
              @click="reportTarget = null"
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                <path d="M6 6l12 12M18 6L6 18" stroke="currentColor" stroke-width="2" stroke-linecap="round" />
              </svg>
            </button>
          </div>
          <div class="mc-report__body">
            <textarea
              v-model="reportReason"
              class="mc-report__input"
              :maxlength="200"
              rows="4"
              :placeholder="t('message.reportPlaceholder')"
            />
            <div class="mc-report__foot">
              <UiButton variant="outline" size="small" @click="reportTarget = null">
                {{ t('common.cancel') }}
              </UiButton>
              <UiButton theme="danger" size="small" :loading="reporting" @click="submitReport">
                {{ t('message.reportSubmit') }}
              </UiButton>
            </div>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.mc-msgpane {
  position: relative;
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  /* 透出 body 上的全站背景（颜色 + 纹理） */
  background: transparent;
}

.mc-msgpane__header {
  position: relative;
  height: 56px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  padding: 0 20px;
  border-bottom: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
}

/* 群聊语音通话横幅：正在进行语音通话——N人 */
.mc-msgpane__groupcall {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  padding: 6px 20px;
  font-size: 13px;
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
  border-bottom: 1px solid var(--td-component-border);
}

.mc-msgpane__groupcall-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--td-success-color, #2ba471);
  animation: mc-groupcall-pulse 1.2s ease-in-out infinite;
}

@keyframes mc-groupcall-pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.3; }
}

/* 右上角动作区（由 ChatLayout 通过 #actions 插槽传入）：
 * 参与弹性布局而不是绝对定位，标题变长时是自己的省略号先截断，不会压到按钮上。 */
.mc-msgpane__actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
  margin-left: 8px;
}

.mc-msgpane__identity {
  flex: 1;
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.mc-msgpane__title {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
  font-weight: 600;
  font-size: 14px;
  line-height: 1.25;
}

.mc-msgpane__name {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-msgpane__sub {
  font-size: var(--mc-fs-sm);
  font-weight: 400;
  line-height: 1.3;
}

/* 返回按钮：仅窄屏（单面板模式）显示 */
.mc-msgpane__back {
  display: none;
  margin-right: 4px;
}

/* 手机（<md）：单面板模式，头部更紧凑，触摸目标放大 */
@media (max-width: 767px) {
  .mc-msgpane__back {
    display: inline-flex;
    /* UiButton small 方形是 28px，低于手指可点范围；补到 40px 并用负边距吃掉
       多出来的尺寸，头高和图标位置都不变 */
    width: 40px;
    height: 40px;
    margin-left: -8px;
    margin-right: 0;
  }

  .mc-msgpane__header {
    height: 52px;
    padding: 0 12px;
  }

  .mc-msgpane__actions {
    gap: 2px;
    margin-left: 2px;
  }

  /* 左右留白收到 12px：360px 宽下每侧多让出 8px 给气泡正文 */
  .mc-msgpane__list {
    padding: 12px;
  }

  /* 回到底部：贴右下角，避开气泡与手势条 */
  .mc-msgpane__jump {
    right: 12px;
    bottom: 8px;
  }
}

.mc-msgpane__list {
  flex: 1;
  min-height: 0;
  padding: 16px 20px;
}

/* 消息流容器：为右下角「回到底部」提供定位上下文，不改变列表本身的 flex 行为 */
.mc-msgpane__feed {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.mc-msgpane__jump {
  position: absolute;
  right: 20px;
  bottom: 12px;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 12px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-pill);
  background: var(--mc-material);
  backdrop-filter: var(--mc-blur);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: var(--mc-fs-sm);
  line-height: 1.2;
  cursor: pointer;
  box-shadow: var(--mc-elev-2);
  transition:
    background-color var(--mc-dur-instant) var(--mc-ease-out),
    transform var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-msgpane__jump:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.mc-msgpane__jump:active {
  transform: scale(0.97);
}

.mc-msgpane__jump:focus-visible {
  outline: 2px solid var(--td-brand-color);
  outline-offset: 2px;
}

.mc-jump-enter-active,
.mc-jump-leave-active {
  transition:
    opacity var(--mc-dur-base) var(--mc-ease-out),
    transform var(--mc-dur-base) var(--mc-ease-out);
}

.mc-jump-enter-from,
.mc-jump-leave-to {
  opacity: 0;
  transform: translateY(6px);
}

.mc-msgpane__loading {
  text-align: center;
  padding: 8px 0;
  font-size: 12px;
}

/* 日期分隔：文字居中 + 两侧细线，和消息流拉开层次 */
.mc-msgpane__date {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 16px 0 6px;
  font-size: 12px;
  color: var(--mc-text-faint);
}

.mc-msgpane__date::before,
.mc-msgpane__date::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--mc-hairline);
}

/* 跳转后的短暂高亮 */
.mc-msg.is-flash {
  animation: mc-msg-flash 1.2s var(--mc-ease-out);
}

@media (prefers-reduced-motion: reduce) {
  .mc-msg.is-flash {
    animation: none;
  }
}

/* 灯箱本体（.mc-lightbox 及 mc-lb 过渡）在 ImageLightbox 组件内，
   父组件的 scoped 样式作用不到它的内部节点。 */

/* ===== 多选 / 合并转发 ===== */
.mc-selectbar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 20px;
  border-bottom: 1px solid var(--mc-hairline);
  background: var(--td-bg-color-container);
}

.mc-selectbar__count {
  flex: 1;
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

/* ===== 群公告 ===== */
.mc-announce {
  margin: 8px 12px 0;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: color-mix(in srgb, var(--td-brand-color) 8%, transparent);
  overflow: hidden;
}

.mc-announce__head {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 7px 10px;
  border: none;
  background: transparent;
  font: inherit;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-primary);
  text-align: left;
  cursor: pointer;
}

.mc-announce__head:hover {
  background: color-mix(in srgb, var(--td-brand-color) 6%, transparent);
}

.mc-announce__head > svg {
  flex-shrink: 0;
  color: var(--td-brand-color);
}

.mc-announce__label {
  flex-shrink: 0;
  color: var(--td-brand-color);
  font-weight: 500;
}

.mc-announce__preview {
  flex: 1;
  min-width: 0;
  color: var(--td-text-color-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-announce__toggle {
  flex-shrink: 0;
  font-size: var(--mc-fs-caption);
  color: var(--td-text-color-placeholder);
}

.mc-announce__body {
  padding: 0 10px 9px;
}

.mc-announce__text {
  margin: 0;
  font-size: var(--mc-fs-body);
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
  user-select: text;
}

.mc-announce__meta {
  margin: 6px 0 0;
  font-size: var(--mc-fs-caption);
}

/* ===== 转发：选择目标会话 ===== */
.mc-forward {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  /* 固定定位不跟 body 的内边距走，安全区在这里单独补 */
  padding: max(24px, var(--mc-safe-top)) max(24px, var(--mc-safe-right)) max(24px, var(--mc-safe-bottom))
    max(24px, var(--mc-safe-left));
  background: var(--mc-overlay);
}

.mc-forward__panel {
  width: 320px;
  max-width: 100%;
  /* dvh 跟随可视视口，键盘/地址栏变化时面板不会超出屏幕 */
  max-height: 70vh;
  max-height: 70dvh;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  box-shadow: var(--mc-elev-3);
  overflow: hidden;
}

.mc-forward__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 14px;
  border-bottom: 1px solid var(--mc-hairline);
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
}

.mc-forward__close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: var(--td-text-color-secondary);
  cursor: pointer;
}

.mc-forward__close:hover {
  background: var(--td-bg-color-container-hover);
}

.mc-forward__list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 6px;
}

.mc-forward__item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  padding: 9px 10px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font: inherit;
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-primary);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-forward__item:hover:not(.is-disabled) {
  background: var(--td-bg-color-container-hover);
}

.mc-forward__item.is-disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.mc-forward__name {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-forward__hint {
  flex-shrink: 0;
  font-size: var(--mc-fs-caption);
  color: var(--td-text-color-placeholder);
}

/* ===== 举报消息 ===== */
.mc-report__body {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 14px 14px;
}

.mc-report__input {
  width: 100%;
  min-height: 88px;
  resize: vertical;
  padding: 8px 10px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 13px;
  line-height: 1.5;
  outline: none;
}

.mc-report__input:focus {
  /* 聚焦态由边框色承担（输入类控件的等价 ring），故上面去默认轮廓 */
  border-color: var(--td-brand-color);
}

.mc-report__foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/* 撤回提示是一行系统文案：居中、不带头像、不带已读/时间戳。
   padding 而不是 margin：虚拟列表里相邻两条的 margin 会折叠，
   实测会变成 0 间隙、两行提示看起来像重影。 */
.mc-msg.is-recalled {
  justify-content: center;
  padding: 5px 0;
}

/* 新会话空态：图标 + 一句话，不铺满整块背景 */
.mc-msgpane__empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  padding: 24px;
  text-align: center;
  color: var(--mc-text-faint);
}

.mc-msgpane__empty-icon {
  width: 48px;
  height: 48px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-secondary);
}

.mc-msgpane__empty p {
  margin: 0;
  font-size: 13px;
  line-height: 1.6;
}

/* 输入区定位上下文：typing 浮层贴在其上方，不与消息流/输入框争高度 */
.mc-msgpane__composer-slot {
  position: relative;
  flex-shrink: 0;
}

.mc-msgpane__typing {
  position: absolute;
  left: 20px;
  right: 20px;
  bottom: calc(100% + 2px);
  z-index: 2;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  font-size: 12px;
  line-height: 22px;
}
</style>

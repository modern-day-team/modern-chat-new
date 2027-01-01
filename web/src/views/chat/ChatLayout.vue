<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import { isEncrypted as isCipher } from '@/core/message/envelope'
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from '@/components/ui/feedback'
import { CallIcon, CameraIcon, CloseIcon, UsergroupIcon } from '@/components/ui/icons'

import AppRail from '@/components/chat/AppRail.vue'
import ConvSidebar from '@/components/chat/ConvSidebar.vue'
import GroupPane from '@/components/chat/GroupPane.vue'
import MessagePane from '@/components/chat/MessagePane.vue'
import { readPluginInstallQuery } from '@/components/chat/pluginMarket'
import PaneResizer from '@/components/common/PaneResizer.vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { lastSeenAnnouncementId, markAnnouncementSeen } from '@/composables/announcement'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { showMessageNotification } from '@/composables/notifications'
import { startPluginHost, stopPluginHost } from '@/composables/pluginHostLazy'
import { useWebSocket } from '@/composables/useWebSocket'
import { convApi } from '@/api'
import { useAgentsStore } from '@/stores/agents'
import { useAuthStore } from '@/stores/auth'
import { useConversationsStore } from '@/stores/conversations'
import { useFavoritesStore } from '@/stores/favorites'
import { useFriendsStore } from '@/stores/friends'
import { PANE_LIMITS, useLayoutStore, type PaneKey } from '@/stores/layout'
import { usePluginsStore } from '@/stores/plugins'
import { useSiteStore } from '@/stores/site'

// 低频面板按需加载：聊天首屏不再下载详情面板 / 收藏 / 通知 / 插件抽屉 / 通话浮层。
// 公告弹窗只在收到公告时显示，同样拆成异步 chunk（gzip ~48KB）。
const AnnouncementDialog = defineAsyncComponent(() => import('@/components/chat/AnnouncementDialog.vue'))
const DetailPanel = defineAsyncComponent(() => import('@/components/chat/DetailPanel.vue'))
const FavoriteDrawer = defineAsyncComponent(() => import('@/components/chat/FavoriteDrawer.vue'))
const NotificationDrawer = defineAsyncComponent(() => import('@/components/chat/NotificationDrawer.vue'))
const PluginDrawer = defineAsyncComponent(() => import('@/components/chat/PluginDrawer.vue'))
const CallOverlay = defineAsyncComponent(() => import('@/components/call/CallOverlay.vue'))
const GroupCallOverlay = defineAsyncComponent(() => import('@/components/call/GroupCallOverlay.vue'))
const AddFriendDialog = defineAsyncComponent(() => import('@/components/chat/AddFriendDialog.vue'))
import { useWsStore } from '@/stores/ws'
import { useCallLauncherStore } from '@/stores/callLauncher'
import { useGroupCallStore } from '@/stores/groupCall'
import UiDialog from '@/components/ui/UiDialog.vue'
import type { ServerFrame } from '@/types/proto'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const layout = useLayoutStore()
const convStore = useConversationsStore()
const friendsStore = useFriendsStore()
const favoritesStore = useFavoritesStore()
const pluginsStore = usePluginsStore()
const site = useSiteStore()
const ws = useWsStore()
const callLauncher = useCallLauncherStore()
const { t, te } = useAppI18n()

/** public/ 资源部署在 /app/ 下，必须带 BASE_URL 前缀；空态品牌图用 PNG（Chrome 的 <img> 不解码 .ico） */
const brandIconUrl = `${import.meta.env.BASE_URL}icon-192.png`

/** 第二栏视图：会话列表 / 联系人（由图标栏驱动） */
const paneView = ref<'chats' | 'contacts'>('chats')
const pluginDrawerVisible = ref(false)
// 打开插件抽屉（含市场深链预填）时才加载宿主：安装/启停需要它挂载运行时。
// force=true：即使当前没有启用插件，管理抽屉也要拿到宿主来启停已安装插件。
watch(pluginDrawerVisible, (v) => {
  if (v) void startPluginHost(true)
})
/** 市场深链预填：URL 预填直到安装成功，名称只做提示横幅 */
const presetInstallUrl = ref('')
const presetInstallName = ref('')

/** 消费官网市场带来的 ?plugin-install 深链（onMounted 与应用内导航时各试一次） */
function consumePresetInstall() {
  const preset = readPluginInstallQuery(route.query as Record<string, unknown>)
  if (!preset) return
  presetInstallUrl.value = preset.url
  presetInstallName.value = preset.name
  pluginDrawerVisible.value = true
  // 用完即清 query：刷新不重弹；抽屉横幅由 presetInstallName 驱动直到安装成功
  const q = { ...route.query }
  delete q['plugin-install']
  delete q['plugin-name']
  void router.replace({ query: q }).catch(() => undefined)
}

watch(
  () => route.query['plugin-install'],
  () => {
    if (route.query['plugin-install']) consumePresetInstall()
  },
)

/** 消费 Agent 市场深链：预填管理弹窗，不自动创建（用户点「创建」才落库） */
// Agent 深链解析属可选层，按需加载（首屏不背 Agent 功能的分发）。
function consumeAgentPreset(): void {
  void (async () => {
    const { readAgentPresetQuery } = await import('@/optional/agent/preset')
    const preset = readAgentPresetQuery(route.query as Record<string, unknown>)
    if (!preset) return
    useAgentsStore().openManager(preset)
    const q = { ...route.query }
    delete q['agent-name']
    delete q['agent-prompt']
    void router.replace({ query: q }).catch(() => undefined)
  })()
}

watch(
  () => route.query['agent-name'],
  () => {
    if (route.query['agent-name']) consumeAgentPreset()
  },
)
const addFriendVisible = ref(false)
const favoriteDrawerVisible = ref(false)
const notificationDrawerVisible = ref(false)

// ===== 全站公告弹窗 =====

const announcementVisible = ref(false)
const announcementContent = ref('')
let offAnnouncement: (() => void) | null = null
let offNotify: (() => void) | null = null

const systemConversation = computed(
  () => convStore.conversations.find((c) => c.type === 3) ?? null,
)

/** 有新公告时弹窗；已读位置存本地，同一条公告只弹一次 */
function showAnnouncement(id: number, content: string) {
  if (!content) return
  markAnnouncementSeen(id)
  announcementContent.value = content
  announcementVisible.value = true
  // 系统通知会话不在列表展示，但未读仍需清掉，避免后端留下永久的未读数
  const convId = systemConversation.value?.id
  if (convId) {
    const conv = convStore.convById(convId)
    if (conv) conv.unreadCount = 0
    void convApi.read(convId, id).catch(() => undefined)
  }
}

/** 在线收到公告帧：系统会话已加载时直接弹 */
function onAnnouncementFrame(frame: ServerFrame) {
  if (frame.type !== 'message' || !systemConversation.value) return
  if (frame.convId !== systemConversation.value.id) return
  // 自己发出的公告不弹（站长发完公告回到聊天页时不该看到自己的公告）
  if (frame.from.id === auth.user?.id) {
    markAnnouncementSeen(frame.id)
    return
  }
  showAnnouncement(frame.id, frame.content)
}

/** 新消息系统通知：页面不可见、非自己发送、会话未免打扰时弹出 */
function notifyPreview(frame: Extract<ServerFrame, { type: 'message' }>): string {
  if (frame.msgType === 'image') return t('chat.previewImage')
  if (frame.msgType === 'audio') return t('chat.previewVoice')
  if (frame.msgType === 'sticker') return t('message.quoteSticker')
  if (frame.msgType === 'video') return t('chat.previewVideo')
  if (frame.msgType === 'call') return t('call.recordTitle')
  if (frame.msgType !== 'text') return t('message.unknownType', { type: frame.msgType })
  // E2EE 会话服务端只有密文：不要把 enc1. 密文直接弹进桌面通知。
  if (isCipher(frame.content)) return t('message.encryptedPreview')
  return frame.content
}

function onMessageNotify(frame: ServerFrame) {
  if (frame.type !== 'message') return
  if (frame.from.id === auth.user?.id) return
  const conv = convStore.convById(frame.convId)
  if (!conv || conv.muted) return
  const name = conv.type === 1 ? (conv.peer?.nickname ?? t('app.name')) : (conv.name ?? t('app.name'))
  showMessageNotification(
    name,
    notifyPreview(frame),
    () => {
      void convStore.openConversation(frame.convId).catch(() => undefined)
    },
    // 按会话区分 tag：多个会话的新消息互不覆盖，同一会话只保留最新一条
    `mc-conv-${frame.convId}`,
  )
}

// 离线期间产生的公告没有 WS 帧：以系统会话最后一条消息为准补弹
watch(
  () => systemConversation.value?.lastMessageId ?? null,
  (id) => {
    if (id === null || id <= lastSeenAnnouncementId()) return
    showAnnouncement(id, systemConversation.value?.lastMessagePreview ?? '')
  },
  { immediate: true },
)

/** 详情面板是否显示（依赖当前会话） */
const showDetail = computed(() => !!convStore.currentConv)
/** 是否有抽屉处于展开状态（决定遮罩显示与 Esc 行为） */
const hasOpenDrawer = computed(() => layout.opened.group || layout.opened.conv || layout.opened.detail)
/**
 * 断线提示：只在此前成功连过之后才显示，避免首屏「连接中」闪一条黄条。
 * 断线期间消息发不出去（会自动进失败态并可重发），先让用户知道是网络问题。
 */
const offline = computed(() => ws.hasConnected && !ws.connected)

/** Esc 收起当前展开的抽屉 */
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && hasOpenDrawer.value) layout.closeAll()
}

/**
 * 双击分隔条：在「常驻 / 抽屉」之间切换。
 * 切成抽屉时立即展开 —— 否则该区域会凭空消失，用户会以为功能丢了。
 */
function togglePane(key: PaneKey) {
  layout.toggleDrawer(key)
  if (layout.panes[key].drawer) layout.open(key)
}

function openAddFriend() {
  addFriendVisible.value = true
}

// WS 连接生命周期（挂载连接、卸载断开、上行出口绑定）
useWebSocket()

/** 首屏引导失败（/api/me 网络错误 / 5xx / 超时），需要给用户可重试入口 */
const bootError = ref(false)
let listenersBound = false

// ===== 一对一视频通话：call.* 帧旁路监听，不进消息状态机 =====
const callRef = ref<InstanceType<typeof CallOverlay> | null>(null)
let offCall: (() => void) | null = null
let offGroupCall: (() => void) | null = null
function onCallFrame(frame: ServerFrame) {
  void callRef.value?.handleFrame(frame)
}
function sendCallFrame(frame: import('@/types/proto').ClientFrame) {
  return ws.send(frame)
}
function onCallError(message: string) {
  void MessagePlugin.warning(message)
}
/** 会话侧「视频通话」按钮调用：对当前单聊对象发起通话 */
function startCallWithPeer(peerId: number, mediaType: 'audio' | 'video' = 'video', convId = 0) {
  // convId 缺省用当前会话：通话记录里的「再次通话」会显式传记录所在会话 id。
  void callRef.value?.startCall(peerId, mediaType, convId || (convStore.currentConv?.id ?? 0))
}
const callPeerId = computed(() => convStore.currentConv?.peer?.id ?? 0)
// 通话入口显示条件：站点开启通话，且后端已配置语音服务器（configured 缺省视为已配置，兼容老后端）。
const callReady = computed(() => site.config.call.enabled && site.config.call.configured !== false)

// ===== 群聊语音通话（mesh）：同一套 call.group.* 帧旁路监听 =====
const groupCallRef = ref<InstanceType<typeof GroupCallOverlay> | null>(null)
const groupCallConvId = computed(() =>
  convStore.currentConv?.type === 2 ? convStore.currentConv.id : 0,
)
function onGroupCallFrame(frame: ServerFrame) {
  void groupCallRef.value?.handleFrame(frame)
}
function startGroupCall() {
  if (!groupCallConvId.value) return
  void groupCallRef.value?.startGroupCall(groupCallConvId.value)
}
function onGroupCallError(message: string) {
  void MessagePlugin.warning(message)
}

// ===== 群聊语音通话邀请：被邀请人收到 call.group.invite 后弹窗提示 =====
const groupCallStore = useGroupCallStore()
/** 接受群通话邀请：切到该群并加入通话。 */
async function acceptGroupCallInvite() {
  const inv = groupCallStore.pendingInvite
  if (!inv) return
  groupCallStore.clearInvite()
  if (convStore.currentConvId !== inv.convId) {
    convStore.currentConvId = inv.convId
  }
  if (groupCallRef.value?.startGroupCall) await groupCallRef.value.startGroupCall(inv.convId)
}

/** 窄屏（<lg）：布局把详情面板强制收起，只看得见抽屉形态 */
const narrow = useMediaQuery('(max-width: 1023px)')

/**
 * 打开详情面板。
 * 窄屏下详情面板只以抽屉形态存在，用户之前没在设置里切过抽屉时 `drawer=false`，
 * 直接 `layout.open('detail')` 会被 `open()` 开头的判断直接 return（点了没反应），
 * 所以先切成抽屉形态再展开。
 */
function openDetailPane() {
  if (!layout.panes.detail.drawer) layout.setDrawer('detail', true)
  layout.open('detail')
}

/** 帧监听与全局快捷键只绑定一次，重试引导不会重复注册 */
function bindGlobalListeners() {
  if (listenersBound) return
  listenersBound = true
  offAnnouncement = ws.onFrame(onAnnouncementFrame)
  offNotify = ws.onFrame(onMessageNotify)
  offCall = ws.onFrame(onCallFrame)
  offGroupCall = ws.onFrame(onGroupCallFrame)
  window.addEventListener('keydown', onKeydown)
}

/**
 * 刷新后的首屏鉴权补拉：网络抖动 / CDN 偶发超时（ApiError status=0 或 5xx/429）时
 * 短暂重试几次，避免一次抖动就停在「加载会话失败」的半死页面（此前用户会误以为掉登录）。
 * 401 已由 http 层统一登出，4xx（429 除外）重试无意义，直接抛出。
 */
async function fetchMeWithRetry(): Promise<void> {
  const statusOf = (e: unknown): number =>
    typeof e === 'object' && e !== null && typeof (e as { status?: unknown }).status === 'number'
      ? (e as { status: number }).status
      : 0
  let lastError: unknown
  // 最多 5 次（总等待 ~4.2s）：刷新时 CDN/网络偶发抖动经常只持续一两秒，多给几次机会，
  // 避免一次抖动就停在「加载会话失败」的半死页面（用户会误以为掉登录）。
  for (let attempt = 1; attempt <= 5; attempt += 1) {
    try {
      await auth.fetchMe()
      return
    } catch (e) {
      lastError = e
      const status = statusOf(e)
      if (status >= 400 && status < 500 && status !== 429) break
      if (attempt < 5) await new Promise((resolve) => setTimeout(resolve, attempt * 400))
    }
  }
  throw lastError
}

let bootRetryTimer: ReturnType<typeof setTimeout> | null = null
let bootRetryCount = 0

async function bootstrap() {
  if (bootRetryTimer) { clearTimeout(bootRetryTimer); bootRetryTimer = null }
  if (!auth.token) {
    await router.push('/login')
    return
  }
  bootError.value = false
  try {
    // 登录/注册/2FA 的响应已经带回完整 user，SPA 内从设置页切回聊天页也有内存态；
    // 只有刷新后 user 为空才需要补拉 /api/me。省掉登录后进聊天页的一次额外 RTT
    //（移动网络下通常 100–300ms），令牌失效仍由后续请求的 401 统一处理。
    if (!auth.user) await fetchMeWithRetry()
  } catch (e) {
    // 非 401 失败（断网 / 502 / 超时）：fetchMe 会直接 throw。若放在 onMounted 里，
    // 后面的会话列表、通知监听、插件宿主都不会初始化，页面会停在半死状态且只能刷新。
    console.warn('[chat] bootstrap failed:', e)
    bootError.value = true
    // 后台自动退避重试（最多 10 次，间隔 1s→5s）：CDN / 网络瞬时故障恢复后自动回到正常页面，
    // 不再一直停在「加载会话失败」的半死状态等用户手动点重新加载
    if (bootRetryCount < 10 && bootRetryTimer === null) {
      bootRetryCount += 1
      bootRetryTimer = setTimeout(() => {
        bootRetryTimer = null
        void bootstrap()
      }, Math.min(1000 * bootRetryCount, 5000))
    }
    return
  }
  bootRetryCount = 0
  if (!auth.user) {
    await router.push('/login')
    return
  }
  try {
    await Promise.all([
      convStore.loadConversations(),
      friendsStore.loadAll(),
      // 收藏 id 供消息菜单判断「收藏 / 取消收藏」，拉取失败不阻断进入聊天
      favoritesStore.load().catch(() => undefined),
      // 插件宿主按需加载（站点没有启用插件时不下载宿主 chunk）；
      // 只启动、不阻塞首屏。插件消息渲染会通过 whenPluginHost() 等待宿主就绪。
      void startPluginHost(),
    ])
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
  // 设置页的「插件」入口通过 ?panel=plugins 回到聊天页并直接打开面板
  if (route.query.panel === 'plugins') {
    pluginDrawerVisible.value = true
    // 导航失败（同路由重复跳转等）不影响页面，吞掉避免未处理 rejection
    void router.replace({ path: '/chat' }).catch(() => undefined)
  }
  // 官网插件市场「一键装进应用」深链：/chat?plugin-install=<url>&plugin-name=<name>。
  // 只打开抽屉并预填 URL，不自动安装——权限确认框始终是人工闸门；
  // 未登录时路由守卫已先带 redirect 去登录，回来后这里才执行。
  consumePresetInstall()
  consumeAgentPreset()
  bindGlobalListeners()
}

onMounted(() => {
  // 通话记录卡片里的「再次通话」通过共享注册表回调到这里（避免逐层传 prop）。
  callLauncher.register((peerId, mediaType, convId) => startCallWithPeer(peerId, mediaType, convId))
  void bootstrap()
})

function retryBoot() {
  void bootstrap()
}

// 离开聊天页（登出 / 切到设置或后台 / 被踢）：停掉插件宿主并卸载 iframe 与监听器
onUnmounted(() => {
  if (bootRetryTimer) { clearTimeout(bootRetryTimer); bootRetryTimer = null }
  offAnnouncement?.()
  offAnnouncement = null
  offNotify?.()
  offNotify = null
  offCall?.()
  offCall = null
  offGroupCall?.()
  offGroupCall = null
  callRef.value?.onWsDisconnect()
  groupCallRef.value?.onWsDisconnect()
  callLauncher.register(null)
  stopPluginHost()
  pluginsStore.reset()
  favoritesStore.reset()
  window.removeEventListener('keydown', onKeydown)
  listenersBound = false
})
</script>

<template>
  <div
    class="mc-layout"
    :style="layout.vars"
    :class="{ 'has-conv': !!convStore.currentConv }"
  >
    <!-- 断线提示：重连成功即消失；期间消息会进失败态，可直接点「重发」 -->
    <div v-if="offline" class="mc-layout__offline" role="status">
      {{ t('chat.reconnecting') }}
    </div>

    <!-- 首屏引导失败（网络/服务端异常）：给可重试入口，避免停在半死页面只能刷新 -->
    <div v-if="bootError" class="mc-layout__boot-error" role="alert">
      <span>{{ t('chat.bootFailed') }}</span>
      <UiButton size="small" theme="primary" variant="outline" @click="retryBoot">
        {{ t('chat.retryBoot') }}
      </UiButton>
    </div>

    <AppRail
      v-model:view="paneView"
      @open-favorites="favoriteDrawerVisible = true"
      @open-notifications="notificationDrawerVisible = true"
    />

    <!-- 分组栏：可拖拽调宽；双击分隔条切换「常驻 / 抽屉」 -->
    <template v-if="paneView === 'chats'">
      <GroupPane
        v-if="!layout.hidden('group')"
        class="mc-pane mc-pane--left"
        :class="{ 'is-drawer': layout.panes.group.drawer }"
      />
      <PaneResizer
        v-if="!layout.panes.group.drawer"
        class="mc-resizer--group"
        :model-value="layout.panes.group.width"
        :min="PANE_LIMITS.group.min"
        :max="PANE_LIMITS.group.max"
        :label="t('layout.resizeGroup')"
        @update:model-value="layout.setWidth('group', $event)"
        @dblclick="togglePane('group')"
      />
    </template>

    <!-- 会话列表 -->
    <ConvSidebar
      v-if="!layout.hidden('conv')"
      class="mc-pane mc-pane--left"
      :class="{ 'is-drawer': layout.panes.conv.drawer }"
      :view="paneView"
      @open-add-friend="openAddFriend"
    />
    <PaneResizer
      v-if="!layout.panes.conv.drawer"
      class="mc-resizer--conv"
      :model-value="layout.panes.conv.width"
      :min="PANE_LIMITS.conv.min"
      :max="PANE_LIMITS.conv.max"
      :label="t('layout.resizeConv')"
      @update:model-value="layout.setWidth('conv', $event)"
      @dblclick="togglePane('conv')"
    />
    <div class="mc-layout__main">
      <!-- 不用 Transition 包裹：mode="out-in" 依赖 requestAnimationFrame 推进离场阶段，
           标签页在后台/不可见时 rAF 被节流，空态元素会永远卡在 leave-active，
           新会话面板始终不挂载 —— 表现为「选了会话但主区不动、发消息像没反应」。
           聊天区切换是高频操作，瞬时切换比过渡动画更可靠。 -->
      <MessagePane v-if="convStore.currentConv" :key="convStore.currentConv.id">
        <!-- 右上角动作区（语音 / 视频通话 + 详情入口）：作为头部插槽渲染，
             由消息头自己占位。以前是绝对定位浮在主区上，
             窄屏下会直接压在群名上，详情面板常驻时还会浮到详情栏上方。 -->
        <template #actions>
          <UiButton
            v-if="callPeerId && callReady"
            variant="text"
            size="small"
            shape="square"
            :aria-label="t('call.startAudio')"
            :title="t('call.startAudio')"
            @click="startCallWithPeer(callPeerId, 'audio')"
          >
            <CallIcon size="16px" />
          </UiButton>
          <UiButton
            v-if="callPeerId && callReady"
            variant="text"
            size="small"
            shape="square"
            :aria-label="t('call.startVideo')"
            :title="t('call.startVideo')"
            @click="startCallWithPeer(callPeerId, 'video')"
          >
            <CameraIcon size="16px" />
          </UiButton>
          <!-- 群聊语音通话：群会话显示入口；单聊没有 peer 时不显示 -->
          <UiButton
            v-if="groupCallConvId && callReady"
            variant="text"
            size="small"
            shape="square"
            :aria-label="t('call.groupStart')"
            :title="t('call.groupStart')"
            @click="startGroupCall"
          >
            <CallIcon size="16px" />
          </UiButton>
          <!-- 详情入口：宽屏下详情面板常驻时无需入口；窄屏（<lg）布局把它强制收起，
               所以那一段必须给出入口，否则手机上根本打不开群成员 / 群设置 -->
          <UiButton
            v-if="showDetail && (layout.panes.detail.drawer || narrow)"
            variant="text"
            size="small"
            shape="square"
            :aria-label="t('layout.openDetail')"
            :title="t('layout.openDetail')"
            @click="openDetailPane"
          >
            <UsergroupIcon size="16px" />
          </UiButton>
        </template>
      </MessagePane>
        <div v-else class="mc-layout__empty">
          <div class="mc-empty">
            <div class="mc-empty__mark" aria-hidden="true">
              <!-- 产品图标作为空态门面标记（PNG，避免 <img> 加载 .ico 破图） -->
              <img
                :src="brandIconUrl"
                alt=""
                width="32"
                height="32"
                decoding="async"
                class="mc-empty__mark-img"
              />
            </div>
            <h1 class="mc-empty__title">{{ t('app.name') }}</h1>
            <p class="mc-empty__slogan">{{ t('app.slogan') }}</p>
            <p class="mc-empty__hint">{{ t('chat.emptyPane') }}</p>
            <!-- 主区只留一个主行动（加好友）。插件属于低频配置，入口在设置页，
                 这里用一行文字链接兜住「新用户不知道有插件」的发现路径。 -->
            <div class="mc-empty__actions">
              <UiButton v-if="paneView !== 'contacts'" theme="primary" @click="openAddFriend">
                {{ t('chat.emptyAddFriend') }}
              </UiButton>
              <button type="button" class="mc-empty__link" @click="pluginDrawerVisible = true">
                {{ t('chat.emptyPlugins') }}
              </button>
            </div>
          </div>
        </div>
    </div>

    <!-- 详情面板：可拖拽调宽；双击分隔条切换「常驻 / 抽屉」 -->
    <PaneResizer
      v-if="showDetail && !layout.panes.detail.drawer"
      class="mc-resizer--detail"
      :model-value="layout.panes.detail.width"
      :min="PANE_LIMITS.detail.min"
      :max="PANE_LIMITS.detail.max"
      invert
      :label="t('layout.resizeDetail')"
      @update:model-value="layout.setWidth('detail', $event)"
      @dblclick="togglePane('detail')"
    />
    <!-- 布局类必须挂在 ChatLayout 自己的元素上：
         DetailPanel 是多根模板，父级 class 会整个丢失（抽屉定位/层级失效，
         遮罩盖住整个面板，表现为「能看到详情但点不了拉黑」） -->
    <div
      v-if="showDetail && !layout.hidden('detail')"
      class="mc-pane mc-pane--right"
      :class="{ 'is-drawer': layout.panes.detail.drawer }"
    >
      <!-- 抽屉形态下的显式关闭入口：手机上没有 Esc，只靠点击遮罩边角不够好发现 -->
      <button
        v-if="layout.panes.detail.drawer"
        type="button"
        class="mc-pane__close"
        :aria-label="t('common.close')"
        :title="t('common.close')"
        @click="layout.close('detail')"
      >
        <CloseIcon size="16px" />
      </button>
      <DetailPanel />
    </div>
    <PluginDrawer
      v-model="pluginDrawerVisible"
      :initial-url="presetInstallUrl"
      :initial-name="presetInstallName"
      @preset-done="presetInstallName = ''"
    />
    <FavoriteDrawer v-model="favoriteDrawerVisible" />
    <NotificationDrawer v-model="notificationDrawerVisible" />
    <AddFriendDialog v-if="addFriendVisible" v-model:visible="addFriendVisible" />
    <AnnouncementDialog
      v-if="announcementVisible"
      v-model:visible="announcementVisible"
      :content="announcementContent"
    />
    <CallOverlay
      ref="callRef"
      :send="sendCallFrame"
      :self-id="auth.user?.id ?? 0"
      @error="onCallError"
    />
    <GroupCallOverlay
      ref="groupCallRef"
      :send="sendCallFrame"
      :self-id="auth.user?.id ?? 0"
      @error="onGroupCallError"
    />

    <!-- 群聊语音通话邀请：被邀请人弹窗确认后加入 -->
    <UiDialog
      :visible="groupCallStore.pendingInvite !== null"
      :header="t('call.groupTitle')"
      :footer="false"
      @update:visible="(v: boolean) => { if (!v) groupCallStore.clearInvite() }"
    >
      <div v-if="groupCallStore.pendingInvite" class="mc-group-invite">
        <p class="mc-group-invite__text">
          {{
            t('call.groupInviteHint', {
              conv: groupCallStore.pendingInvite.convName,
              inviter: groupCallStore.pendingInvite.inviterName,
            })
          }}
        </p>
        <div class="mc-group-invite__actions">
          <UiButton variant="outline" size="small" @click="groupCallStore.clearInvite()">
            {{ t('call.groupInviteDecline') }}
          </UiButton>
          <UiButton theme="primary" size="small" @click="acceptGroupCallInvite">
            {{ t('call.groupInviteAccept') }}
          </UiButton>
        </div>
      </div>
    </UiDialog>

    <!-- 抽屉遮罩：点击空白处收起 -->
    <div v-if="hasOpenDrawer" class="mc-layout__scrim" @click="layout.closeAll()" />
  </div>
</template>

<style scoped>
.mc-layout {
  height: 100%;
  display: flex;
  overflow: hidden;
  /* 抽屉浮层的定位上下文 */
  position: relative;
}

/* 群聊语音通话邀请弹窗 */
.mc-group-invite {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 260px;
}

.mc-group-invite__text {
  margin: 0;
  font-size: 14px;
  line-height: 1.6;
  color: var(--td-text-color-primary);
}

.mc-group-invite__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/* ===== 布局：可拖拽宽度 + 抽屉形态 ===== */

/* 抽屉形态：脱离 flex 流，浮在主区上方（不挤压消息区） */
.mc-pane.is-drawer {
  position: absolute;
  top: 0;
  bottom: 0;
  z-index: 30;
  box-shadow: var(--mc-elev-3);
  animation: mc-drawer-in var(--mc-dur-base) var(--mc-ease-out);
}

.mc-pane--left.is-drawer {
  /* 贴着图标栏右侧（宽度随断点变化，见 main.css 的 --mc-rail-w） */
  left: var(--mc-rail-w, 56px);
}

.mc-pane--right.is-drawer {
  right: 0;
  animation-name: mc-drawer-in-right;
}

/* 详情面板容器：常驻时是普通 flex 子项，宽度由内部 .mc-detail 的 width 决定 */
.mc-pane--right {
  display: flex;
  flex-shrink: 0;
  min-height: 0;
}

/* 抽屉形态的关闭按钮：贴右上角（面板顶部右侧是空白区，不会压住标题与搜索框） */
.mc-pane__close {
  position: absolute;
  top: 8px;
  right: 8px;
  z-index: 31;
  width: 32px;
  height: 32px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: var(--mc-material);
  backdrop-filter: var(--mc-blur);
  color: var(--td-text-color-secondary);
  cursor: pointer;
  transition:
    color var(--mc-dur-fast) var(--mc-ease-out),
    background-color var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-pane__close:hover {
  color: var(--td-text-color-primary);
  background: var(--td-bg-color-container-hover);
}

.mc-pane__close:focus-visible {
  outline: 2px solid var(--td-brand-color);
  outline-offset: 1px;
}

/* 断线提示：浮在顶部居中，重连后自动消失 */
.mc-layout__offline {
  position: absolute;
  top: 10px;
  left: 50%;
  z-index: 60;
  transform: translateX(-50%);
  padding: 5px 14px;
  border-radius: var(--mc-radius-pill);
  background: var(--td-warning-color);
  color: var(--td-text-color-anti);
  font-size: 12px;
  line-height: 1.5;
  white-space: nowrap;
  box-shadow: var(--mc-elev-2);
  pointer-events: none;
}

/* 首屏引导失败：顶部居中的常驻提示，带重试按钮 */
.mc-layout__boot-error {
  position: absolute;
  top: 10px;
  left: 50%;
  z-index: 60;
  display: flex;
  gap: 10px;
  align-items: center;
  transform: translateX(-50%);
  padding: 5px 6px 5px 14px;
  border-radius: var(--mc-radius-pill);
  background: var(--td-error-color);
  color: var(--td-text-color-anti);
  font-size: 12px;
  line-height: 1.5;
  box-shadow: var(--mc-elev-2);
}

/* 抽屉遮罩：点击空白处收起 */
.mc-layout__scrim {
  position: absolute;
  inset: 0;
  z-index: 25;
  background: var(--mc-overlay);
}

@keyframes mc-drawer-in {
  from {
    opacity: 0;
    transform: translateX(-12px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@keyframes mc-drawer-in-right {
  from {
    opacity: 0;
    transform: translateX(12px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .mc-pane.is-drawer {
    animation: none;
  }
}

/* 会话区固定占位：切换会话/空态时只做淡入淡出，不推动右侧详情栏 */
.mc-layout__main {
  flex: 1;
  min-width: 0;
  display: flex;
}

.mc-layout__empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background-color: transparent;
}


/* 空会话页承担产品门面：身份、一句定位、两个可直接执行的动作。
 * 收进一块轻卡片，避免在自定义背景图/纹理上直接读文字。 */
.mc-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  width: 360px;
  max-width: 100%;
  padding: 36px 32px 32px;
  text-align: center;
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  box-shadow: var(--mc-shadow-1);
}

/* 空状态逐层入场：标记 → 标题 → 定位语 → 提示 → 动作 */
.mc-empty > * {
  animation: mc-fade-up var(--mc-dur-slow) var(--mc-ease-out) both;
}

.mc-empty__mark {
  animation-name: mc-pop-in;
}

.mc-empty__title {
  animation-delay: 40ms;
}

.mc-empty__slogan {
  animation-delay: 70ms;
}

.mc-empty__hint {
  animation-delay: 100ms;
}

.mc-empty__actions {
  animation-delay: 140ms;
}

.mc-empty__mark {
  width: 52px;
  height: 52px;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--mc-radius-lg);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
  color: var(--td-brand-color);
}

.mc-empty__mark-img {
  width: 32px;
  height: 32px;
  object-fit: contain;
}

.mc-empty__title {
  margin: 16px 0 0;
  font-size: var(--mc-fs-display);
  font-weight: 600;
  letter-spacing: -0.01em;
  line-height: 1.3;
}

.mc-empty__slogan {
  margin: 6px 0 0;
  font-size: 13px;
  line-height: 1.5;
  color: var(--td-text-color-secondary);
}

.mc-empty__hint {
  margin: 14px 0 0;
  font-size: 12px;
  line-height: 1.6;
  color: var(--mc-text-faint);
}

.mc-empty__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 14px;
  margin-top: 20px;
}

/* 次要入口：文字链接，不与主按钮争夺注意力 */
.mc-empty__link {
  border: none;
  background: none;
  padding: 0;
  font: inherit;
  font-size: 13px;
  color: var(--mc-link, var(--td-brand-color));
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 3px;
  text-decoration-color: transparent;
  transition: text-decoration-color var(--mc-dur-fast, 120ms) var(--mc-ease-in-out);
}

.mc-empty__link:hover {
  text-decoration-color: currentcolor;
}

/* 平板（<lg）：收起详情面板与分组栏（抽屉形态被用户展开时仍然显示） */
@media (max-width: 1023px) {
  .mc-layout > .mc-pane--right:not(.is-drawer) {
    display: none;
  }

  .mc-layout :deep(.group-pane:not(.is-drawer)) {
    display: none;
  }

  /* 面板已经隐藏了，分隔条也要一起消失，否则屏幕上留一根拖不动的空白条 */
  .mc-layout > .mc-resizer--detail,
  .mc-layout > .mc-resizer--group {
    display: none;
  }
}

/* 手机（<md）：第二栏与消息区互斥显示；进入会话后图标栏也收起，
   把 56px 宽度让给消息气泡与输入框（返回列表靠消息头的返回键）。 */
@media (max-width: 767px) {
  .mc-layout.has-conv :deep(.app-rail) {
    display: none;
  }
  /* 详情抽屉按视口收窄：280px 在 360px 屏上会顶满，留一点主区可见（点空白可关闭） */
  .mc-layout > .mc-pane--right.is-drawer {
    width: min(88vw, 320px);
  }

  .mc-layout > .mc-pane--right.is-drawer :deep(.mc-detail) {
    width: 100%;
  }

  /* 抽屉形态不作互斥：用户主动展开时要能看到（否则点了入口像没反应） */
  .mc-layout.has-conv :deep(.mc-sidebar:not(.is-drawer)) {
    display: none;
  }

  .mc-layout:not(.has-conv) :deep(.mc-msgpane),
  .mc-layout:not(.has-conv) .mc-layout__empty {
    display: none;
  }

  /* 没有选中会话时主区整个让出来：只隐藏里面的子元素会留下一条 1-2 十 px 的窄条，
     宽屏看不出来，手机上就是列表右侧多出的一块底纹。 */
  .mc-layout:not(.has-conv) .mc-layout__main {
    display: none;
  }

  /* 单栏模式：列表栏占满整行。它平时按 --mc-w-conv（默认 300px）固定宽，
     手机只剩这一栏时右侧会空出一条底纹，320px 屏还会直接截掉列表右半边。 */
  .mc-layout :deep(.mc-sidebar:not(.is-drawer)) {
    flex: 1 1 auto;
    width: auto;
    max-width: 100%;
    border-right: none;
  }

  /* 会话栏的拖拽手柄在单栏模式下没有意义，留着只是图标栏右侧的一条空白色带 */
  .mc-layout > .mc-resizer--conv {
    display: none;
  }

  /* 空态卡片让出边距，把有限的竖向空间留给文案与动作 */
  .mc-layout__empty {
    padding: 16px;
  }

  .mc-layout .mc-empty {
    padding: 24px 20px 22px;
  }
}
</style>


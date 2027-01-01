<script setup lang="ts">
/**
 * 单条消息行（从 MessagePane 抽出）。
 *
 * 抽取目的：宿主面板的响应式依赖极多（flash / 菜单 / 多选 / 贴底状态 /
 * 表情选择器……），原先任意一项变化都会重跑整个大模板、重建全部可见气泡。
 * 现在每行是独立组件——props 只传消息对象引用与少量标量，消息对象在
 * store 里原地修改时本行的渲染作用域照样跟踪；其余行因 props 未变被
 * Vue 跳过，消息突发的渲染成本从「整面板重渲」降为「仅受影响的行」。
 * 宿主的成员昵称缓存 / 已读回执等经 inject 的稳定函数读取（见
 * messageRowContext.ts，依赖跟踪发生在本组件作用域）。
 */
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ENC2_PREFIX, ENC_PREFIX, isEncrypted } from '@/core/message/envelope'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { MessagePlugin } from '@/components/ui/feedback'
import VoiceMessage from './VoiceMessage.vue'
import { FEATURES } from '@/config/features'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatHm } from '@/composables/format'
import { downloadFile, fileNameFromUrl } from '@/composables/download'
import { useAuthStore } from '@/stores/auth'
import { useSiteStore } from '@/stores/site'
import { useVideoAutoLoadStore } from '@/stores/videoAutoLoad'
import { useConversationsStore } from '@/stores/conversations'
import type { Message, ReplyBrief } from '@/types/proto'
import { isRenderedOk, renderedNodes } from './pluginRenders'
import { callRecordCounterpartId, callRecordTitleKey, canRecallMessage, formatCallDuration, isOutgoingCallRecord, parseCallRecord } from '@/lib/messageRules'
import { CameraIcon } from '@/components/ui/icons'
import { useCallLauncherStore } from '@/stores/callLauncher'
import { messageRowKey } from './messageRowContext'
import { useUploadCacheUrl } from '@/composables/useUploadCacheUrl'

const props = defineProps<{
  msg: Message
  /** jumpToMessage 定位高亮 */
  flash: boolean
  /** 多选模式选中态（仅 selectMode 下有意义） */
  selected: boolean
  selectMode: boolean
  /** 表情选择器是否在本行打开 */
  pickerOpen: boolean
  /** 1=单聊（发送状态文案），2=群聊（头像下显示成员名） */
  convType: number
  /** 对方已读游标（单聊已读状态） */
  peerReadUpTo: number
}>()

const ctx = inject(messageRowKey)
if (!ctx) throw new Error('MessageRow 必须在 MessagePane 内使用（缺 messageRowCtx）')

/**
 * 媒体渲染地址：本客户端刚上传过的文件命中本地缓存时返回 blob: 地址，
 * 直接读本地 Blob，不再回源下载；未命中或任何异常都原样使用远端 URL。
 */
const mediaSrc = useUploadCacheUrl(() => props.msg.content)
const videoAutoLoad = useVideoAutoLoadStore()
function videoAutoLoadBytesFor(message: Message): number | undefined {
  return videoAutoLoad.sizeFor(message, auth.user?.id)
}

/**
 * 视频播放器按需加载：视频消息占比低、组件含自定义进度条/音量/全屏逻辑，
 * 静态引入会让所有聊天用户为它买单。首次遇到视频消息时再拉该 chunk，
 * 其余消息（文本/图片/语音）首屏不再下载。
 */
const VideoPlayer = defineAsyncComponent(() => import('./VideoPlayer.vue'))
const VideoThumb = defineAsyncComponent(() => import('./VideoThumb.vue'))

/** 合并转发卡片同样低频：只有 chatcard 消息才需要，按需加载。 */
const MergeForwardCard = defineAsyncComponent(() => import('./MergeForwardCard.vue'))

/**
 * 插件消息的声明式 UI 渲染器：只有插件消息渲染成功后才需要。
 * 它携带 Naive UI 控件与 markdown 解析器，静态引入会让所有聊天用户
 * 为「可能一条插件消息都没有」的运行时买单。
 */
const DeclarativeNodes = defineAsyncComponent(() => import('@/components/declarative'))

/**
 * 图片加载淡入：骨架底色 → 原图，避免白块闪烁（稳定渲染）。
 *
 * 键必须稳定：乐观消息（id 为负）在服务端回显后会被替换成 id 为正的新对象，
 * 但组件实例与 <img> 都不重建。若仍以 msg.id 为键，id 一变 has() 就为 false，
 * 已缓存图片又不会再触发 load，气泡会永久停在透明状态。
 * 优先用 clientMsgId，缺省才退回 id。
 */
const imageKey = computed(() => props.msg.clientMsgId || String(props.msg.id))
const loadedImages = reactive(new Set<string>())
/** 加载失败单独记一份：给出可见提示，而不是留一个永久空白的骨架块 */
const failedImages = reactive(new Set<string>())
const imageEl = ref<HTMLImageElement | null>(null)

function onImageLoad() {
  loadedImages.add(imageKey.value)
}

function onImageError() {
  failedImages.add(imageKey.value)
}

/**
 * msg.id 变化（乐观消息回显）时不会重发 load 事件：
 * 此时若图片其实已解码完成，主动补记新键，维持淡入终态。
 */
watch(
  imageKey,
  async () => {
    await nextTick()
    if (imageEl.value?.complete && imageEl.value.naturalWidth > 0) loadedImages.add(imageKey.value)
  },
  { immediate: true },
)

const convStore = useConversationsStore()
const auth = useAuthStore()
const siteStore = useSiteStore()
const { t } = useAppI18n()

const mine = computed(
  () => props.msg.senderId === auth.user?.id && props.msg.senderKind !== 'agent',
)

// ===== 通话记录消息（msgType=call） =====
const callLauncher = useCallLauncherStore()
/** 解析失败（历史脏数据）返回 null，模板回退到通用渲染。 */
const callRecord = computed(() =>
  props.msg.msgType === 'call' ? parseCallRecord(props.msg.content) : null,
)
/** 这条记录是不是「我发起的那通」：消息 senderId 就是发起方，只有该侧展示「再次通话」。 */
const callRecordOutgoing = computed(() =>
  !!callRecord.value && isOutgoingCallRecord(props.msg.senderId, auth.user?.id),
)
/**
 * 对方昵称：单聊优先取会话对端，群聊查成员表，未加载时回退到用户编号。
 *
 * 呼入记录的对方是「发起方」（消息 senderId），不是记录里的 peerId —— 呼入时 peerId 是
 * 接收方（当前用户自己），拿它查成员名会在群聊里显示成自己的名字。呼入时名称优先用
 * 服务端写入的 callerName，缺失（旧记录 / 服务端查不到用户）则按发起方 id 反查。
 */
const callRecordPeerName = computed(() => {
  const rec = callRecord.value
  if (!rec) return ''
  const outgoing = callRecordOutgoing.value
  const incoming = !outgoing
  if (incoming && rec.callerName) return rec.callerName
  const counterpartId = callRecordCounterpartId(rec, props.msg.senderId, outgoing)
  if (counterpartId === null) return ''
  const peer = convStore.currentConv?.peer
  if (peer && peer.id === counterpartId) return peer.nickname
  return ctx!.memberName(counterpartId)
})
const callRecordDuration = computed(() =>
  callRecord.value ? formatCallDuration(callRecord.value.seconds) : '',
)
/** 记录标题按记录里的 mediaType 显示「语音通话 / 视频通话」（此前一律「语音通话」）。 */
const callRecordTitle = computed(() =>
  t(callRecordTitleKey(callRecord.value?.mediaType)),
)
const callRecordIsVideo = computed(() => callRecord.value?.mediaType === 'video')
/** 通话方向图标文案：呼出 / 呼入。 */
const callRecordDirection = computed(() => {
  if (!callRecord.value) return ''
  if (callRecordOutgoing.value) return t('call.recordOutgoing')
  return t('call.recordIncoming')
})
function redialFromRecord() {
  const rec = callRecord.value
  if (!rec || !callRecordOutgoing.value) return
  callLauncher.start(rec.peerId, rec.mediaType, props.msg.conversationId)
}

/** 撤回时限（本地提示用，服务端仍会再校验一次；与 MessagePane 共用同一判断） */
function canRecall(m: Message): boolean {
  return canRecallMessage(m, auth.user?.id, siteStore.config.recallMinutes)
}

/** 文件消息显示的原始文件名：复用下载层的解析（正确处理 ?X-Signature=...&name= 的预签名地址） */
function fileName(content: string): string {
  return fileNameFromUrl(content, t('message.fileFallbackName'))
}

/**
 * 文件消息的内联预览：消息记录不带 MIME（msgType 由上传入口决定，走「文件」入口的图片会存成 file），
 * 因此按文件名扩展名推断——常见图片直接显示，音频/视频交给对应播放器，其它类型仍走下载卡片。
 */
const FILE_PREVIEW_IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'webp', 'gif', 'bmp', 'avif'])
const FILE_PREVIEW_AUDIO_EXT = new Set(['mp3', 'ogg', 'oga', 'm4a', 'wav', 'flac', 'aac'])
const FILE_PREVIEW_VIDEO_EXT = new Set(['mp4', 'mov', 'm4v'])

const fileExt = computed(() => {
  const name = fileName(props.msg.content)
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
})

const filePreviewKind = computed<'image' | 'audio' | 'video' | 'webm' | 'none'>(() => {
  if (props.msg.msgType !== 'file') return 'none'
  const ext = fileExt.value
  if (FILE_PREVIEW_IMAGE_EXT.has(ext)) return 'image'
  if (ext === 'webm') return 'webm' // 既可能是音频也可能是视频，先读元数据探测
  if (FILE_PREVIEW_AUDIO_EXT.has(ext)) return 'audio'
  if (FILE_PREVIEW_VIDEO_EXT.has(ext)) return 'video'
  return 'none'
})

/** 内联预览加载失败 → 退回下载卡片；hevc=true 时额外展示编码提示 */
const filePreviewFailed = ref(false)
const filePreviewHevc = ref(false)

function failFilePreview(hevc = false) {
  filePreviewFailed.value = true
  filePreviewHevc.value = hevc
}

/** 视频播放器报告解码不支持（code 3/4，如 HEVC）→ 降级为文件卡片 */
function onFileVideoUnsupported() {
  failFilePreview(true)
}

/** .webm 探测：有视频轨（videoWidth > 0）按视频播，否则按音频播 */
const webmProbeEl = ref<HTMLVideoElement | null>(null)
const webmKind = ref<'unknown' | 'video' | 'audio'>('unknown')

function onWebmMeta() {
  const el = webmProbeEl.value
  webmKind.value = el && el.videoWidth > 0 ? 'video' : 'audio'
}

function onWebmProbeError() {
  failFilePreview(false)
}

// 列表会复用行组件：切换消息时重置预览状态，避免上一条的失败/探测结果影响下一条
watch(
  () => props.msg.content,
  () => {
    filePreviewFailed.value = false
    filePreviewHevc.value = false
    webmKind.value = 'unknown'
  },
)

/** 下载中：按钮转「下载中…」，同时挡住重复点击（工具层也有一道按 URL 的去重） */
const downloading = ref(false)

async function downloadFileMsg(m: Message) {
  // 多选模式下点击=勾选（交给行容器的 click），不在这里下载
  if (props.selectMode) return
  if (downloading.value) return
  downloading.value = true
  try {
    // 统一走 fetch → blob → <a download>：跨域直链上 <a download> 是无效的，
    // 以前直接给 href，txt 会被浏览器当网页预览，用户拿不到文件
    const outcome = await downloadFile(m.content, { fileName: fileName(m.content) })
    if (outcome === 'fallback') void MessagePlugin.warning(t('message.downloadFallback'))
    else if (outcome === 'failed') void MessagePlugin.error(t('message.downloadFailed'))
  } finally {
    downloading.value = false
  }
}

function quoteText(r: ReplyBrief): string {
  if (r.isRecalled) return t('message.quoteRecalled')
  if (r.msgType === 'image') return t('message.quoteImage')
  if (r.msgType === 'audio') return t('message.quoteAudio')
  if (r.msgType === 'sticker') return t('message.quoteSticker')
  if (r.msgType === 'video') return t('message.quoteVideo')
  if (r.msgType === 'chatcard') return t('message.quoteCard')
  if (r.msgType === 'file') return t('message.quoteFile')
  // 引用块里绝不能把 enc1./enc2. 密文直接显示出来：解密中（content 为占位文案）
  // 走下一行原样展示，尚未解开（密文或解密失败置空）统一回退到占位文案。
  if (isEncrypted(r.content)) return t('message.decrypting')
  return r.content || t('message.decrypting')
}

/** 撤回提示文案：自己显示「你」，别人显示其昵称 */
function recallLabel(m: Message): string {
  return mine.value ? t('message.recalledByYou') : t('message.recalledBy', { name: ctx!.senderName(m) })
}

// ===== @ 高亮 =====

function escapeRe(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/**
 * 把正文按「@昵称」切段，高亮其中的 @ 部分。
 * 只在消息确实带 mentions 时才做，普通文本走原样渲染，不额外开销。
 */
function textParts(m: Message): { t: string; at: boolean }[] {
  // 用前缀判断而不是 isEncrypted 类型守卫：后者会把 string 的 false 分支收窄成 never
  if (m.content.startsWith(ENC_PREFIX) || m.content.startsWith(ENC2_PREFIX))
    return [{ t: t('message.decrypting'), at: false }]
  if (m.msgType !== 'text' || !m.mentions?.length) return [{ t: m.content, at: false }]
  const names = m.mentions.map((id) => ctx!.memberName(id)).filter(Boolean)
  if (!names.length) return [{ t: m.content, at: false }]
  const re = new RegExp(`(@(?:${names.map(escapeRe).join('|')}))`, 'g')
  return m.content
    .split(re)
    .filter((s) => s !== '')
    .map((s) => ({ t: s, at: names.some((n) => s === `@${n}`) }))
}

/** 失败消息重发：复用 store 的 resend（重置 pending 并重新发帧） */
function retrySend(m: Message) {
  if (!m.failed) return
  convStore.resend(m)
}

const REACTION_EMOJIS = ['👍', '❤️', '😂', '😮', '😢', '🎉']

// ===== 触摸长按菜单 =====
//
// 桌面端右键即可弹出操作菜单，但触摸设备没有 contextmenu（部分浏览器还会
// 长按后弹原生菜单）。这里用 pointer 事件补一个 500ms 长按入口，复用同一个
// openMenu；位移超过阈值即视为滚动，取消长按，避免滑动列表时误弹。

const LONG_PRESS_MS = 500
const LONG_PRESS_MOVE_PX = 10
let pressTimer: ReturnType<typeof setTimeout> | undefined
let pressX = 0
let pressY = 0
/** 长按已弹菜单：吞掉紧随其后的 click，防止点图触发大图预览 */
let suppressClick = false

function clearPressTimer() {
  if (pressTimer) {
    clearTimeout(pressTimer)
    pressTimer = undefined
  }
}

function onPointerDown(e: PointerEvent) {
  // 鼠标右键/左键已有原生入口；多选模式下点击行为是勾选，不抢长按
  if (props.selectMode || e.pointerType === 'mouse') return
  const m = props.msg
  if (m.isRecalled || m.id <= 0) return
  // 长按在行内交互控件上时不弹菜单，交给控件自己的行为。
  // [role="slider"]：视频进度条 / 音量条——触摸设备长按 500ms 会被这里误判成
  // 消息长按，弹出右键菜单并把拖动打断。
  const target = e.target as HTMLElement | null
  if (target?.closest('button, a, input, textarea, select, [role="button"], [role="slider"]')) return
  pressX = e.clientX
  pressY = e.clientY
  clearPressTimer()
  pressTimer = setTimeout(() => {
    pressTimer = undefined
    suppressClick = true
    ctx!.openMenu(
      new MouseEvent('contextmenu', { clientX: pressX, clientY: pressY, bubbles: true, cancelable: true }),
      m,
    )
  }, LONG_PRESS_MS)
}

function onPointerMove(e: PointerEvent) {
  if (!pressTimer) return
  if (Math.hypot(e.clientX - pressX, e.clientY - pressY) > LONG_PRESS_MOVE_PX) clearPressTimer()
}

function onRowClickCapture(e: MouseEvent) {
  if (!suppressClick) return
  suppressClick = false
  e.preventDefault()
  e.stopPropagation()
}

/** 多选模式的键盘勾选：只在行本身获得焦点时响应，避免内部按钮的回车冒泡重复勾选 */
function onRowKeydown(e: KeyboardEvent) {
  if (!props.selectMode || e.target !== e.currentTarget) return
  if (e.key === 'Enter' || e.key === ' ' || e.key === 'Spacebar') {
    e.preventDefault()
    ctx!.toggleSelect(props.msg)
  }
}

onBeforeUnmount(clearPressTimer)
</script>

<template>
  <div
    class="mc-msg"
    :class="{
      mine,
      'is-recalled': msg.isRecalled,
      'is-flash': flash,
      'is-selected': selectMode && selected,
      'is-selecting': selectMode,
    }"
    :role="selectMode ? 'checkbox' : undefined"
    :tabindex="selectMode ? 0 : undefined"
    :aria-checked="selectMode ? selected : undefined"
    :aria-label="selectMode ? t('message.select') : undefined"
    @click.capture="onRowClickCapture"
    @click="selectMode && ctx!.toggleSelect(msg)"
    @keydown="onRowKeydown"
    @contextmenu.prevent="ctx!.openMenu($event, msg)"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="clearPressTimer"
    @pointercancel="clearPressTimer"
  >
    <!-- 多选标记 -->
    <span
      v-if="selectMode && !msg.isRecalled"
      class="mc-msg__check"
      :class="{ 'is-on': selected }"
      aria-hidden="true"
    >✓</span>
    <!-- 头像：自己的消息也显示（.mine 的 row-reverse 会把它排到最右）。
         撤回提示是系统文案，居中显示，不带头像。 -->
    <AvatarBadge
      v-if="!msg.isRecalled"
      :name="ctx!.senderName(msg)"
      :src="ctx!.senderAvatar(msg)"
      :color="ctx!.senderAvatarColor(msg)"
      :size="32"
    />
    <div class="mc-msg__body">
      <div
        v-if="(convType === 2 || msg.senderKind === 'agent') && !mine && !msg.isRecalled"
        class="mc-msg__sender text-placeholder"
      >
        {{ msg.senderKind === 'agent' ? ctx!.senderName(msg) : ctx!.memberName(msg.senderId) }}
      </div>

      <!-- 转发标注：转发不保留原作者，只标来源性质 -->
      <div v-if="msg.forwarded && !msg.isRecalled" class="mc-msg__forward">
        <svg width="11" height="11" viewBox="0 0 24 24" fill="none" aria-hidden="true">
          <path
            d="M4 8h11a5 5 0 0 1 0 10H8M4 8l4-4M4 8l4 4"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        {{ t('message.forwarded') }}
      </div>

      <!-- 引用：点一下跳到原消息 -->
      <div
        v-if="msg.replyTo && !msg.isRecalled"
        class="mc-msg__quote"
        role="button"
        tabindex="0"
        @click="ctx!.jumpToMessage(msg.replyTo.id)"
        @keydown.enter="ctx!.jumpToMessage(msg.replyTo.id)"
      >
        <span class="mc-msg__quote-name">{{ msg.replyTo.senderNickname || '…' }}</span>
        <span class="mc-msg__quote-text">{{ quoteText(msg.replyTo) }}</span>
      </div>

      <!-- 撤回：满 3 分钟后整条从列表中过滤掉 -->
      <div v-if="msg.isRecalled" class="mc-msg__bubble recalled">
        {{ recallLabel(msg) }}
      </div>

      <!-- 图片：点击放大 -->
      <div v-else-if="msg.msgType === 'image'" class="mc-msg__media">
        <!-- 不能用 loading="lazy"：DynamicScroller 依赖测量 item 高度，
             图片未加载时高度为 0 → 永远进不了视口 → 永远不会加载（死循环）。
             虚拟滚动本身已经保证只渲染视口附近的消息，无需再 lazy。 -->
        <img
          ref="imageEl"
          :src="mediaSrc"
          :alt="t('message.openImage')"
          decoding="async"
          :class="{ 'is-loaded': loadedImages.has(imageKey), 'is-failed': failedImages.has(imageKey) }"
          @load="onImageLoad"
          @error="onImageError"
          @click="ctx!.onMediaClick(msg, $event)"
          @contextmenu.prevent.stop="ctx!.openImageMenu($event, msg)"
        />
        <span v-if="failedImages.has(imageKey)" class="mc-msg__media-failed" role="img">
          {{ t('common.opFailed') }}
        </span>
      </div>

      <!-- 语音：自定义气泡（宽度随时长、进度条、同时只播一条） -->
      <VoiceMessage
        v-else-if="msg.msgType === 'audio'"
        :src="mediaSrc"
        :mine="mine"
      />

      <!-- 视频：只显示首帧缩略图，点击在弹层里播放（固定 16:9 避免列表跳动） -->
      <div v-else-if="msg.msgType === 'video'" class="mc-msg__video" @contextmenu.prevent.stop="ctx!.openMenu($event, msg)">
        <VideoThumb :src="mediaSrc" :source-url="msg.content" :auto-load-bytes="videoAutoLoadBytesFor(msg)" />
      </div>

      <!-- 表情：透明底、无气泡（和图片区分：表情是"贴"在对话里的） -->
      <div v-else-if="msg.msgType === 'sticker'" class="mc-msg__sticker">
        <img
          ref="imageEl"
          :src="mediaSrc"
          :alt="t('message.quoteSticker')"
          decoding="async"
          :class="{ 'is-loaded': loadedImages.has(imageKey), 'is-failed': failedImages.has(imageKey) }"
          @load="onImageLoad"
          @error="onImageError"
          @click="ctx!.onMediaClick(msg, $event)"
          @contextmenu.prevent.stop="ctx!.openImageMenu($event, msg)"
        />
        <span v-if="failedImages.has(imageKey)" class="mc-msg__media-failed" role="img">
          {{ t('common.opFailed') }}
        </span>
      </div>

      <!-- 文件：常见图片/音视频直接内联预览，其它类型统一下载入口（fetch→blob→a[download]），
           不用 <a href download>：跨域直链上 download 属性无效，txt 会被当网页打开 -->
      <div v-else-if="msg.msgType === 'file'" class="mc-msg__file">
        <!-- 图片：PNG/JPG/WEBP/GIF 等常见格式在网页内直接预览 -->
        <div v-if="filePreviewKind === 'image' && !filePreviewFailed" class="mc-msg__media mc-msg__preview-media">
          <img :src="mediaSrc" :alt="fileName(msg.content)" @error="failFilePreview(false)" />
        </div>

        <!-- .webm：既可能是音频也可能是视频，先探测轨道再决定用哪种播放器 -->
        <template v-else-if="filePreviewKind === 'webm' && !filePreviewFailed">
          <video
            v-if="webmKind === 'unknown'"
            ref="webmProbeEl"
            class="mc-msg__probe"
            :src="mediaSrc"
            preload="metadata"
            @loadedmetadata="onWebmMeta"
            @error="onWebmProbeError"
          />
          <VideoPlayer
            v-else-if="webmKind === 'video'"
            :src="mediaSrc"
            :source-url="msg.content"
            :auto-load-bytes="videoAutoLoadBytesFor(msg)"
            @unsupported="onFileVideoUnsupported"
          />
          <audio
            v-else
            class="mc-msg__audio"
            :src="mediaSrc"
            controls
            preload="metadata"
            @error="failFilePreview(false)"
          />
        </template>

        <!-- 视频：HEVC 等编码在浏览器里解不开时，由 VideoPlayer 上报后降级为文件卡片 -->
        <VideoPlayer
          v-else-if="filePreviewKind === 'video' && !filePreviewFailed"
          :src="mediaSrc"
          :source-url="msg.content"
          :auto-load-bytes="videoAutoLoadBytesFor(msg)"
          @unsupported="onFileVideoUnsupported"
        />

        <!-- 音频 -->
        <audio
          v-else-if="filePreviewKind === 'audio' && !filePreviewFailed"
          class="mc-msg__audio"
          :src="mediaSrc"
          controls
          preload="metadata"
          @error="failFilePreview(false)"
        />

        <!-- 预览失败或不支持预览的类型：退回下载卡片 -->
        <button
          v-if="filePreviewKind === 'none' || filePreviewFailed"
          type="button"
          class="mc-msg__file-link"
          :class="{ 'is-busy': downloading }"
          :aria-busy="downloading"
          :title="fileName(msg.content)"
          @click="downloadFileMsg(msg)"
        >
          <span class="mc-msg__file-icon" aria-hidden="true">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none">
              <path
                d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linejoin="round"
              />
              <path d="M14 3v5h5" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round" />
            </svg>
          </span>
          <span class="mc-msg__file-meta">
            <span class="mc-msg__file-name">{{ fileName(msg.content) }}</span>
            <span class="mc-msg__file-hint text-placeholder">
              {{ downloading ? t('message.downloading') : t('message.fileDownload') }}
            </span>
          </span>
        </button>

        <!-- 解码器缺失提示（黄色） -->
        <p v-if="filePreviewFailed && filePreviewHevc" class="mc-msg__file-note">
          {{ t('message.hevcUnsupported') }}
        </p>
      </div>
      <!-- 合并转发卡片：固定高度摘要，详情走抽屉 -->
      <MergeForwardCard v-else-if="msg.msgType === 'chatcard'" :msg="msg" />

      <!-- 通话记录：结束后由服务端写入，展示通话方向 / 时长 / 对方；
           发起方一侧可点击再次发起同一类型的通话 -->
      <div
        v-else-if="callRecord"
        class="mc-msg__call"
        :class="{ 'is-outgoing': callRecordOutgoing, 'is-clickable': callRecordOutgoing && callLauncher.available() }"
        :role="callRecordOutgoing && callLauncher.available() ? 'button' : undefined"
        :tabindex="callRecordOutgoing && callLauncher.available() ? 0 : undefined"
        :title="callRecordOutgoing ? t('call.recordAgain') : ''"
        @click.stop="redialFromRecord"
        @keydown.enter.stop="redialFromRecord"
      >
        <span class="mc-msg__call-icon" aria-hidden="true">
          <CameraIcon v-if="callRecordIsVideo" size="18px" />
          <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none">
            <path
              d="M6.5 3.5h3l1.5 4-2 1.5a12 12 0 0 0 6 6l1.5-2 4 1.5v3a2 2 0 0 1-2.2 2A17 17 0 0 1 4.5 5.7 2 2 0 0 1 6.5 3.5Z"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linejoin="round"
            />
          </svg>
        </span>
        <span class="mc-msg__call-body">
          <span class="mc-msg__call-title">
            {{ callRecordTitle }}<template v-if="callRecordPeerName"> · {{ callRecordPeerName }}</template>
          </span>
          <span class="mc-msg__call-meta">
            {{ callRecordDirection }} · {{ callRecordDuration }}
          </span>
        </span>
      </div>

      <!-- 自定义类型：插件白名单渲染 -->
      <div v-else-if="msg.msgType !== 'text'" class="mc-msg__bubble custom">
        <DeclarativeNodes v-if="isRenderedOk(msg)" :nodes="renderedNodes(msg)" />
        <span v-else class="text-placeholder">
          {{ t('message.unknownType', { type: msg.msgType }) }}
        </span>
      </div>

      <!-- 普通文本 -->
      <div
        v-else
        class="mc-msg__bubble"
        :class="{
          pending: msg.pending,
          failed: msg.failed,
          agent: msg.senderKind === 'agent',
          streaming: msg.senderKind === 'agent' && msg.pending,
        }"
      >
        <span v-if="msg.senderKind === 'agent' && !msg.content" class="text-placeholder">
          {{ t('agent.thinking') }}
        </span>
        <span v-else class="mc-msg__text">
          <template v-for="(p, pi) in textParts(msg)" :key="pi">
            <span v-if="p.at" class="mc-msg__at">{{ p.t }}</span>
            <template v-else>{{ p.t }}</template>
          </template>
        </span>
        <span
          v-if="canRecall(msg)"
          class="mc-msg__recall"
          role="button"
          tabindex="0"
          :aria-label="t('message.recallAria')"
          @click.stop="ctx!.recall(msg)"
          @keydown.enter="ctx!.recall(msg)"
        >{{ t('message.recall') }}</span>
        <span
          v-if="msg.senderKind === 'agent' && msg.pending && msg.agentRunId"
          class="mc-msg__recall"
          role="button"
          tabindex="0"
          @click.stop="ctx!.cancelAgent(msg)"
          @keydown.enter="ctx!.cancelAgent(msg)"
        >{{ t('agent.cancel') }}</span>
        <span v-if="msg.failed" class="mc-msg__resend" @click.stop="convStore.resend(msg)">
          {{ t('message.resend') }}
        </span>
      </div>

      <!-- 表情回应：已有点击切换，+ 展开预设表情。
           开关在 src/config/features.ts（FEATURES.reactions） -->
      <div
        v-if="FEATURES.reactions && !msg.isRecalled && msg.id > 0"
        class="mc-msg__reactions"
      >
        <button
          v-for="r in msg.reactions ?? []"
          :key="r.emoji"
          type="button"
          class="mc-msg__reaction"
          :class="{ 'is-mine': r.mine }"
          @click="ctx!.react(msg, r.emoji)"
        >
          {{ r.emoji }}<span class="num">{{ r.count }}</span>
        </button>
        <button
          type="button"
          class="mc-msg__reaction-add"
          :aria-label="t('message.addReaction')"
          :title="t('message.addReaction')"
          @click="ctx!.toggleReactionPicker(msg.id)"
        >
          +
        </button>
        <div v-if="pickerOpen" class="mc-msg__reaction-picker">
          <button
            v-for="e in REACTION_EMOJIS"
            :key="e"
            type="button"
            @click="ctx!.react(msg, e)"
          >
            {{ e }}
          </button>
        </div>
      </div>

      <div class="mc-msg__meta text-placeholder num">
        <!-- 发送失败：所有会话类型都给重试入口（原来只有单聊显示了文字，群里连提示都没有） -->
        <button
          v-if="msg.failed"
          type="button"
          class="mc-msg__retry"
          :aria-label="t('message.resend')"
          @click.stop="retrySend(msg)"
        >
          {{ t('message.sendFailed') }} | {{ t('message.resend') }}
        </button>
        <template v-else-if="mine && convType === 1">
          {{ ctx!.messageStatus(msg) }} |
        </template>
        {{ formatHm(msg.createdAt) }}
        <span v-if="msg.editedAt"> | {{ t('message.edited') }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mc-msg {
  display: flex;
  gap: 10px;
  /* 气泡之间的呼吸感：上下各 11px。
     用 padding 而非 margin：DynamicScroller 按 wrapper 高度测量 item，
     margin 不计入会导致相邻消息的 meta 行互相贴边、视觉上被裁。 */
  padding: 11px 0;
}

.mc-msg.mine {
  flex-direction: row-reverse;
}

.mc-msg__body {
  max-width: 64%;
  display: flex;
  flex-direction: column;
}

.mc-msg.mine .mc-msg__body {
  align-items: flex-end;
}

.mc-msg__sender {
  font-size: 12px;
  margin-bottom: 2px;
}

/* ===== 引用块 ===== */
.mc-msg__quote {
  display: flex;
  flex-direction: column;
  gap: 1px;
  max-width: 100%;
  margin-bottom: 4px;
  padding: 5px 9px;
  border-left: 2px solid var(--td-brand-color);
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  cursor: pointer;
  transition: background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-msg__quote:hover {
  background: var(--td-bg-color-container-hover);
}

.mc-msg__quote-name {
  font-size: var(--mc-fs-caption);
  color: var(--td-brand-color);
}

.mc-msg__quote-text {
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

@keyframes mc-msg-flash {
  0%,
  40% {
    background: color-mix(in srgb, var(--td-brand-color) 14%, transparent);
    border-radius: var(--mc-radius-md);
  }
  100% {
    background: transparent;
  }
}

/* ===== 图片 / 语音消息 ===== */
.mc-msg__media {
  /* 加载失败提示浮在固定占位区上 */
  position: relative;
  width: min(240px, 62vw);
  /* 固定 4:3 占位：图片是异步到达的，只留 min-height 会在加载完成后把虚拟列表整段撑高 */
  aspect-ratio: 4 / 3;
  border-radius: var(--mc-radius-lg);
  overflow: hidden;
  background: var(--td-bg-color-container);
  line-height: 0;
}

.mc-msg__media img {
  display: block;
  width: 100%;
  height: 100%;
  /* contain 保留完整画面（截图/长图不被裁切），容器尺寸始终固定 */
  object-fit: contain;
  cursor: zoom-in;
}

.mc-msg__sticker img {
  display: block;
  width: 100%;
  max-height: 280px;
  object-fit: cover;
  cursor: zoom-in;
}

/* 分层渲染：先显示容器骨架底色，图片解码完成后淡入（只改 opacity，不触发布局） */
.mc-msg__media img,
.mc-msg__sticker img {
  opacity: 0;
  transition: opacity var(--mc-dur-base) var(--mc-ease-out);
}

.mc-msg__media img.is-loaded,
.mc-msg__sticker img.is-loaded,
.mc-msg__media img.is-failed,
.mc-msg__sticker img.is-failed {
  opacity: 1;
}

/* 加载失败：不留下永久空白的骨架块，给一行可见提示 */
.mc-msg__media-failed {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 8px;
  font-size: var(--mc-fs-sm);
  line-height: normal;
  color: var(--td-text-color-placeholder);
  text-align: center;
  background: var(--td-bg-color-container);
}

.mc-msg__sticker {
  position: relative;
}

/* 视频容器只负责固定 16:9 与圆角；video 元素本身由 VideoPlayer 的 scoped
   样式负责（父组件的 scoped 选择器进不到子组件内部，写在这里是死代码）。 */
.mc-msg__video {
  width: min(260px, 62vw);
  aspect-ratio: 16 / 9;
  border-radius: var(--mc-radius-lg);
  overflow: hidden;
  /* 视频流未就绪时的播放底：灯箱底档（不随主题反转） */
  background: var(--mc-overlay-deep);
  line-height: 0;
}

/* 视频尺寸由子组件 VideoPlayer 自绘（16:9 占位 + object-fit: contain），
   这里只负责外框，不再直接命中子组件内部的 <video>。 */
/* 手机：竖屏视频按视口宽度走，别在窄屏里只占 62%。
   这条规则必须留在行组件内：父组件 MessagePane 的 scoped 样式
   只会命中本组件根节点，作用不到这里的后代元素。 */
@media (max-width: 768px) {
  .mc-msg__video {
    width: min(70vw, 260px);
  }
}

/* 发送失败的重发入口：低调但可点，不用另起一行 */
.mc-msg__retry {
  padding: 0;
  border: none;
  background: transparent;
  color: var(--td-error-color);
  font: inherit;
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 2px;
}

.mc-msg__retry:hover {
  color: var(--td-error-color);
  text-decoration-thickness: 2px;
}

/* 表情：不套气泡背景，透明贴图 */
.mc-msg__sticker img {
  display: block;
  width: 120px;
  height: 120px;
  object-fit: contain;
  cursor: zoom-in;
}

.mc-msg__bubble {
  position: relative;
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  padding: 8px 12px;
  word-break: break-word;
  white-space: pre-wrap;
}

/* 气泡朝头像方向收一个角，弱化方向感，不额外画尾巴 */
.mc-msg:not(.mine) .mc-msg__bubble {
  border-top-left-radius: 4px;
}

.mc-msg.mine .mc-msg__bubble {
  background: var(--td-brand-color);
  border-color: transparent;
  border-top-right-radius: 4px;
  color: var(--td-text-color-anti);
}

.mc-msg__bubble.pending {
  opacity: 0.55;
}

.mc-msg__bubble.failed {
  outline: 1px solid var(--td-error-color);
}

/* Agent 回复：淡品牌底与人类气泡区分；流式时尾部闪烁光标 */
.mc-msg__bubble.agent {
  background: var(--td-brand-color-light);
  border-color: transparent;
}

.mc-msg__bubble.streaming .mc-msg__text::after {
  content: '';
  display: inline-block;
  width: 2px;
  height: 1em;
  margin-left: 2px;
  background: var(--td-brand-color);
  vertical-align: -2px;
  animation: mc-agent-caret 1s steps(2, start) infinite;
}

@keyframes mc-agent-caret {
  0%,
  50% {
    opacity: 1;
  }
  51%,
  100% {
    opacity: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .mc-msg__bubble.streaming .mc-msg__text::after {
    animation: none;
    opacity: 1;
  }
}

.mc-msg__bubble.recalled {
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  background: transparent;
  border-color: transparent;
  box-shadow: none;
  padding: 2px 0;
}

.mc-msg.is-selecting {
  padding-left: 6px;
  padding-right: 6px;
  border-radius: var(--mc-radius-sm);
  cursor: pointer;
}

.mc-msg.is-selected {
  background: color-mix(in srgb, var(--td-brand-color) 10%, transparent);
}

.mc-msg__check {
  flex-shrink: 0;
  align-self: center;
  width: 18px;
  height: 18px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--td-component-border);
  border-radius: 50%;
  background: var(--td-bg-color-container);
  color: transparent;
  font-size: 12px;
  line-height: 1;
}

.mc-msg__check.is-on {
  border-color: var(--td-brand-color);
  background: var(--td-brand-color);
  color: var(--td-text-color-anti);
}

/* ===== 转发：气泡上的来源标注 ===== */
.mc-msg__forward {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  margin-bottom: 2px;
  font-size: var(--mc-fs-caption);
  color: var(--td-text-color-placeholder);
}

/* 必须盖过 .mc-msg.mine .mc-msg__bubble（3 类选择器）：
   否则自己撤回的提示会被染成品牌蓝底白字，看起来像一条真消息。 */
.mc-msg.is-recalled .mc-msg__bubble.recalled {
  background: transparent;
  color: var(--td-text-color-placeholder);
  border-color: transparent;
  box-shadow: none;
}

.mc-msg.is-recalled .mc-msg__body {
  max-width: 100%;
  align-items: center;
}

.mc-msg.is-recalled .mc-msg__meta {
  display: none;
}

.mc-msg__bubble.custom {
  white-space: normal;
}

.mc-msg__text {
  user-select: text;
}

/* 被 @ 的昵称：微信里是蓝色，这里跟随气泡前景色加粗，亮暗都可读 */
.mc-msg__at {
  font-weight: 600;
  color: var(--td-brand-color);
}

.mc-msg.mine .mc-msg__at {
  color: var(--td-text-color-anti);
  text-decoration: underline;
  text-underline-offset: 2px;
}

.mc-msg__recall,
.mc-msg__resend {
  position: absolute;
  top: 50%;
  transform: translateY(-50%);
  font-size: 12px;
  color: var(--td-text-color-placeholder);
  cursor: pointer;
  opacity: 0;
  transition: opacity var(--mc-dur-instant) var(--mc-ease-out);
  user-select: none;
  white-space: nowrap;
}

.mc-msg__recall {
  right: -46px;
}

.mc-msg.mine .mc-msg__recall {
  left: -46px;
  right: auto;
}

.mc-msg:hover .mc-msg__recall,
.mc-msg:focus-within .mc-msg__recall {
  opacity: 1;
}

.mc-msg__recall:focus-visible {
  opacity: 1;
  outline: 1px solid var(--td-brand-color);
  border-radius: 2px;
}

.mc-msg__resend {
  right: -52px;
  color: var(--td-error-color);
  opacity: 1;
}

/* ===== 表情回应 ===== */
.mc-msg__reactions {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  margin-top: 4px;
}

.mc-msg__reaction,
.mc-msg__reaction-add {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 7px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-pill);
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 12px;
  line-height: 18px;
  cursor: pointer;
  transition:
    border-color var(--mc-dur-fast) var(--mc-ease-out),
    background-color var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-msg__reaction:hover,
.mc-msg__reaction.is-mine {
  border-color: var(--td-brand-color);
}

.mc-msg__reaction.is-mine {
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.08));
  color: var(--td-brand-color);
}

.mc-msg__reaction .num {
  font-size: 11px;
  color: var(--td-text-color-secondary);
}

.mc-msg__reaction.is-mine .num {
  color: var(--td-brand-color);
}

.mc-msg__reaction-add {
  width: 22px;
  height: 22px;
  padding: 0;
  justify-content: center;
  border-style: dashed;
  color: var(--td-text-color-placeholder);
  opacity: 0;
}

.mc-msg:hover .mc-msg__reaction-add,
.mc-msg:focus-within .mc-msg__reaction-add,
.mc-msg__reaction-add:focus-visible {
  opacity: 1;
}

.mc-msg__reaction-picker {
  position: absolute;
  bottom: calc(100% + 6px);
  left: 0;
  z-index: 20;
  display: flex;
  gap: 2px;
  padding: 4px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-container);
  box-shadow: var(--mc-shadow-2);
}

.mc-msg.mine .mc-msg__reaction-picker {
  left: auto;
  right: 0;
}

.mc-msg__reaction-picker button {
  width: 30px;
  height: 30px;
  padding: 0;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
}

.mc-msg__reaction-picker button:hover {
  background: var(--td-bg-color-container-hover);
}

.mc-msg__meta {
  font-size: var(--mc-fs-sm);
  /* 明确行高：12px 字体在默认行高下中文字形下缘容易被裁 */
  line-height: 18px;
  margin-top: 4px;
  user-select: none;
  letter-spacing: 0.01em;
}

/* 触摸设备没有 hover：撤回 / 加表情这类 hover 才显形的入口必须常显，
   否则手机端只能长按菜单，行内入口全部不可达。
   注意写在 MessageRow 自己的 scoped 样式里——写在 MessagePane 里只能命中
   子组件根元素，碰不到这里的内部节点。 */
@media (hover: none) {
  .mc-msg__recall,
  .mc-msg__reaction-add {
    opacity: 1;
  }
}

.mc-msg__file {
  max-width: 320px;
}

/* 文件消息内联预览：图片直接显示在气泡里 */
.mc-msg__preview-media {
  width: min(280px, 70vw);
}

/* 预览图片不需要淡入遮罩（没有 is-loaded 状态），否则永远是透明 */
.mc-msg__preview-media img {
  opacity: 1;
}

/* .webm 探测用的隐藏视频元素：只读元数据判断音视频轨 */
.mc-msg__probe {
  display: none;
}

/* 文件消息里的音频播放器 */
.mc-msg__audio {
  display: block;
  width: min(280px, 70vw);
  margin-top: 4px;
}

/* 解码器缺失提示（黄色） */
.mc-msg__file-note {
  margin: 6px 0 0;
  font-size: 11px;
  line-height: 1.5;
  color: var(--td-warning-color);
}

.mc-msg__file-link {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--mc-radius-md);
  border: 1px solid var(--mc-hairline);
  background: var(--td-bg-color-page);
  color: inherit;
  /* 从 <a> 换成 <button>：按钮默认样式要清掉，否则字体/对齐/宽度都不对 */
  font: inherit;
  text-align: left;
  text-decoration: none;
  cursor: pointer;
  transition: border-color var(--mc-dur-instant) var(--mc-ease-out), background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-msg__file-link:hover {
  border-color: var(--td-brand-color);
  background: var(--td-brand-color-light);
}

/* 下载中：降到半透明表示在跑，避免用户以为没反应连点 */
.mc-msg__file-link.is-busy {
  opacity: 0.65;
  cursor: progress;
}

.mc-msg__file-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  flex: none;
  border-radius: 9px;
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
}

.mc-msg__file-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.mc-msg__file-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--mc-text-strong, var(--td-text-color-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-msg__file-hint {
  font-size: 11px;
}

/* ===== 通话记录消息（msgType=call） ===== */
.mc-msg__call {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 190px;
  max-width: 260px;
  padding: 8px 12px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
}
.mc-msg__call.is-clickable {
  cursor: pointer;
}
.mc-msg__call.is-clickable:hover {
  border-color: var(--td-brand-color);
}
.mc-msg__call-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 50%;
  color: var(--td-brand-color);
  background: var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
}
.mc-msg__call-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.mc-msg__call-title {
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mc-msg__call-meta {
  font-size: 12px;
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
}
</style>

<script setup lang="ts">
import {
  computed,
  defineAsyncComponent,
  nextTick,
  onBeforeUnmount,
  onMounted,
  ref,
  watch,
} from 'vue'
import { MessagePlugin } from '@/components/ui/feedback'
import UiButton from '@/components/ui/UiButton.vue'
import UiPopup from '@/components/ui/UiPopup.vue'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { mediaApi, stickerApi, type Sticker } from '@/api'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatMonthDayHm } from '@/composables/format'
import { useAuthStore } from '@/stores/auth'
import { useAgentsStore } from '@/stores/agents'
import { useConversationsStore } from '@/stores/conversations'
import { useE2EEStore } from '@/stores/e2ee'
import { useSiteStore } from '@/stores/site'
import { useVideoAutoLoadStore } from '@/stores/videoAutoLoad'
import type { AgentBrief, ConversationMember } from '@/types/proto'
import { classifyMediaError } from '@/components/call/logic'
import UploadProgressStack from './UploadProgressStack.vue'

/** Agent 管理与审批都是低频弹窗：只在真正打开时加载，不占聊天首屏 */
const AgentManagerDialog = defineAsyncComponent(() => import('./AgentManagerDialog.vue'))
const AgentApprovalDialog = defineAsyncComponent(() => import('./AgentApprovalDialog.vue'))

const convStore = useConversationsStore()
/**
 * 本组件实例所属的会话 id：必须在这里捕获。
 * 切会话是 store 先改 currentConvId、本组件随后因 :key 重建/卸载；
 * 卸载时再读 currentConvId 已经是新会话，会把旧会话的未决草稿落定到新会话上。
 */
const myConvId = convStore.currentConvId
const auth = useAuthStore()
const siteStore = useSiteStore()
const videoAutoLoad = useVideoAutoLoadStore()
const { t, te } = useAppI18n()

/** 消息长度上限跟随后台配置；达到 90% 时计数变警示色 */
const maxMessageLength = computed(() => siteStore.config.maxMessageLength)
/** 正在编辑的消息：非 null 时输入区进入编辑模式 */
const editing = computed(() => convStore.editingMessage)

/** 我在当前会话的成员行：用于判断是否被禁言 */
const myMember = computed(() => {
  const id = convStore.currentConvId
  if (!id) return null
  return (convStore.membersByConv[id] ?? []).find((m) => m.userId === auth.user?.id) ?? null
})

const muteTick = ref(Date.now())
const mutedUntil = computed(() => {
  // Date.now() 不是响应式依赖，时间流逝不会让本 computed 重算：
  // 读一下 muteTick，禁言到期后由下面的低频 tick 触发重新求值，输入区才能自动解锁
  void muteTick.value
  const v = myMember.value?.mutedUntil
  if (!v) return null
  return new Date(v).getTime() > Date.now() ? v : null
})

// 仅在存在生效中的禁言时每 30 秒 bump 一次；到期后 mutedUntil 变 null，自然停转
let muteTickTimer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  muteTickTimer = setInterval(() => {
    if (mutedUntil.value) muteTick.value = Date.now()
  }, 30_000)
})
onBeforeUnmount(() => {
  clearInterval(muteTickTimer)
  // 切会话（输入框随 :key 重建）前落定本实例的未决草稿：去抖窗口内的最后几个字不能丢
  convStore.flushDraft(myConvId)
})

/** 群全员禁言：提示对所有成员常驻展示；普通成员不能发言，群主/管理员不受影响 */
const muteAllActive = computed(() => {
  const c = convStore.convById(convStore.currentConvId)
  return !!c && c.type === 2 && !!c.muteAll
})
const muteAllBlocked = computed(() => {
  const id = convStore.currentConvId
  const c = convStore.convById(id)
  if (!c || c.type !== 2 || !c.muteAll) return false
  // 公共聊天室按系统权限（站长 / 管理员）判定能否发言：唯一识别标志是默认群名（与后端 IsPublicGroup 一致）
  const isPublicRoom = c.name === '公共聊天室'
  if (isPublicRoom) return !(auth.user?.owner === true || auth.user?.role === 'admin')
  // 会话列表接口自带 myRole，成员接口还没回来时也能拿到角色
  const role = myMember.value?.role || c.myRole
  // 成员列表尚未加载时不能臆断为被禁言（此前 !role 会让群主也被误判）
  if (!role) return false
  return role === 'member'
})

const canSpeak = computed(() => !mutedUntil.value && !muteAllBlocked.value)

// ===== Agent 选择 =====

const agents = useAgentsStore()
const e2ee = useE2EEStore()
const agentOpen = ref(false)
const managerOpen = computed({
  get: () => agents.managerOpen,
  set: (v: boolean) => (v ? agents.openManager(agents.managerPreset) : agents.closeManager()),
})
const activeAgentId = ref<number | null>(null)

/** 当前会话已绑定且启用的 Agent；为空时入口仍展示，引导去管理页绑定 */
const boundAgents = computed<AgentBrief[]>(() => {
  const id = convStore.currentConvId
  if (!id) return []
  return (agents.convAgents[id] ?? []).filter((a) => a.enabled)
})

const convEncrypted = computed(() => {
  const id = convStore.currentConvId
  return !!id && e2ee.isEnabled(id)
})
const agentDisabled = convEncrypted

/** 群聊仅群主/管理员可轮换密钥，单聊成员均可 */
const canRotateKey = computed(() => {
  if (!convEncrypted.value) return false
  const c = convStore.convById(convStore.currentConvId)
  if (!c) return false
  if (c.type !== 2) return true
  const role = myMember.value?.role || c.myRole
  return role === 'owner' || role === 'admin'
})
const rotatingKey = ref(false)
async function rotateE2EEKey() {
  const id = convStore.currentConvId
  if (!id || !canRotateKey.value || rotatingKey.value) return
  rotatingKey.value = true
  try {
    await e2ee.rotateKey(id)
    void MessagePlugin.success(t('e2ee.rotateDone'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    rotatingKey.value = false
  }
}

const activeAgent = computed(
  () => boundAgents.value.find((a) => a.id === activeAgentId.value) ?? null,
)
const pendingApproval = computed(() => (myConvId ? convStore.pendingApprovalFor(myConvId) : null))

function onApprovalDecision(decision: 'approve' | 'reject') {
  const approval = pendingApproval.value
  if (!myConvId || !approval) return
  convStore.approveAgent(myConvId, approval.approvalId, decision)
}

watch(
  () => convStore.currentConvId,
  (id) => {
    activeAgentId.value = null
    agentOpen.value = false
    if (id) void agents.loadConvAgents(id)
  },
  { immediate: true },
)

// 被解绑/停用后自动退出 Agent 模式，避免下一条消息发给已不可用的 Agent
watch(boundAgents, (list) => {
  if (activeAgentId.value && !list.some((a) => a.id === activeAgentId.value)) {
    activeAgentId.value = null
  }
})

function selectAgent(a: AgentBrief) {
  activeAgentId.value = a.id
  agentOpen.value = false
  void nextTick(() => inputRef.value?.focus())
}

function openAgentManager() {
  agentOpen.value = false
  agents.openManager(agents.managerPreset)
}

function fmtMuted(ts: string): string {
  return formatMonthDayHm(ts)
}

// 群成员变更（被禁言/解禁）后刷新成员缓存
watch(
  () => convStore.convChangeTick,
  () => {
    const id = convStore.currentConvId
    if (id) void convStore.loadMembers(id, true)
  },
)

// 从草稿恢复：切换会话回来时，之前打了一半的内容还在。
// 先落定未决草稿再读，避免刚切走 300ms 内的内容还停在 pendingDrafts 里看不到。
if (myConvId) convStore.flushDraft(myConvId)
const text = ref(myConvId ? convStore.draftOf(myConvId) : '')
const lastTypingAt = ref(0)
const inputRef = ref<HTMLTextAreaElement | null>(null)
/** 中文输入法组合期间按 Enter 是选词，不应发送 */
const composing = ref(false)

const MAX_ROWS_HEIGHT = 144

function resize() {
  const el = inputRef.value
  if (!el) return
  el.style.height = 'auto'
  el.style.height = `${Math.min(el.scrollHeight, MAX_ROWS_HEIGHT)}px`
}

watch(text, (v) => {
  void nextTick(resize)
  // 编辑态不回写草稿，否则会把原本打了一半的内容覆盖成被编辑消息的正文
  if (myConvId && !editing.value) convStore.setDraft(myConvId, v)
})

// 插件写草稿后同步输入区；编辑态跳过，避免覆盖正在编辑的消息正文
watch(
  () => convStore.draftRevision,
  () => {
    if (!myConvId || editing.value) return
    text.value = convStore.draftOf(myConvId)
    void nextTick(resize)
  },
)

/** 进入编辑态前的正文：取消编辑要还原它，而不是把用户的草稿清空 */
const draftBackup = ref('')

// 进入编辑态：把正文填进输入框并聚焦
watch(editing, (m) => {
  if (!m) return
  draftBackup.value = text.value
  text.value = m.content
  stickerOpen.value = false
  void nextTick(() => {
    resize()
    inputRef.value?.focus()
  })
})

function cancelEdit() {
  convStore.setEditingMessage(null)
  text.value = draftBackup.value
  draftBackup.value = ''
}

onMounted(() => {
  resize()
  // @ 选人需要成员列表；放到空闲时段预热，既保留"输入 @ 不用等"的体验，
  // 又不与首屏消息/图片请求争带宽（在慢网上尤其明显）。
  const warm = () => {
    if (convStore.currentConvId) void convStore.loadMembers(convStore.currentConvId)
  }
  if (typeof requestIdleCallback === 'function') requestIdleCallback(warm, { timeout: 1500 })
  else setTimeout(warm, 300)
})

// ===== 图片上传 =====

const imageInput = ref<HTMLInputElement | null>(null)
/**
 * 并发上传计数而非布尔标志：图片、视频、语音可能同时上传，
 * 用共享布尔值时先完成的那条会把 uploading 置 false，后一条仍在传就被误判为「已结束」，
 * 按钮提前解禁、提示提前消失。
 */
const activeUploads = ref(0)
const uploading = computed(() => activeUploads.value > 0)

function pickImage() {
  imageInput.value?.click()
}

/**
 * 发送前压缩：手机直出照片动辄 3-5 MB，实际显示宽度不过 240px，
 * 直传是纯粹的带宽与存储浪费。这里按最大边 1600 缩到 webp，
 * 实测常见照片能压掉 70-90%。
 *
 * 几点保守处理：
 *  - 小图（<300 KB）不动，避免二次编码反而变大
 *  - 压缩结果比原图大就用原图
 *  - 任何一步失败都回退原图，不能因为压缩失败就发不出去
 */
const COMPRESS_MAX_EDGE = 1600
const COMPRESS_QUALITY = 0.82
const COMPRESS_SKIP_BELOW = 300 * 1024

async function compressImage(file: File): Promise<Blob> {
  if (file.size < COMPRESS_SKIP_BELOW || !file.type.startsWith('image/')) return file
  // GIF 是多帧动画，canvas 重绘只能得到静态首帧：与小图一样原样上传，保住动画
  if (file.type === 'image/gif') return file
  try {
    const bitmap = await createImageBitmap(file)
    const scale = Math.min(1, COMPRESS_MAX_EDGE / Math.max(bitmap.width, bitmap.height))
    const w = Math.max(1, Math.round(bitmap.width * scale))
    const h = Math.max(1, Math.round(bitmap.height * scale))

    const canvas = document.createElement('canvas')
    canvas.width = w
    canvas.height = h
    const ctx = canvas.getContext('2d')
    if (!ctx) {
      bitmap.close?.()
      return file
    }
    ctx.drawImage(bitmap, 0, 0, w, h)
    bitmap.close?.()

    const blob = await new Promise<Blob | null>((resolve) =>
      canvas.toBlob(resolve, 'image/webp', COMPRESS_QUALITY),
    )
    if (!blob || blob.size >= file.size) return file
    return blob
  } catch {
    return file // 浏览器不支持 webp / 解码失败：原图上传
  }
}

async function onImageChange(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 允许连续选同一个文件
  const convId = convStore.currentConvId
  if (!file || !convId) return
  // 图片上限跟随后台配置（提示文案里的数字也一起换）
  const maxImage = siteStore.config.maxImageMB << 20
  if (file.size > maxImage) {
    void MessagePlugin.warning(t('message.imageTooLargeMB', { mb: siteStore.config.maxImageMB }))
    return
  }
  activeUploads.value += 1
  try {
    const payload = await compressImage(file)
    const name = payload === file ? file.name : file.name.replace(/\.\w+$/, '') + '.webp'
    const r = await mediaApi.upload('image', payload, name)
    sendMediaMsg(convId, 'image', r.url)
  } catch (err) {
    void MessagePlugin.error(te(err))
  } finally {
    activeUploads.value -= 1
  }
}

// ===== 视频上传 =====
//
// 不做前端转码：浏览器里转视频必然要 WebAssembly + 长时间占用主线程，
// 收益远不如「压缩图片」明显。体积上限跟随后台配置（默认 30 MB）。
const videoInput = ref<HTMLInputElement | null>(null)

function pickVideo() {
  videoInput.value?.click()
}

async function onVideoChange(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 允许连续选同一个文件
  const convId = convStore.currentConvId
  if (!file || !convId) return
  const maxVideo = siteStore.config.maxVideoMB << 20
  if (file.size > maxVideo) {
    void MessagePlugin.warning(t('message.videoTooLargeMB', { mb: siteStore.config.maxVideoMB }))
    return
  }
  activeUploads.value += 1
  try {
    const r = await mediaApi.upload('video', file, file.name || 'video.mp4')
    const sent = await sendMediaMsg(convId, 'video', r.url)
    if (sent) videoAutoLoad.recordOwn(sent.clientMsgId, file.size)
  } catch (err) {
    void MessagePlugin.error(te(err))
  } finally {
    activeUploads.value -= 1
  }
}

// ===== 表情包 =====
//
// 表情是"收藏关系 + URL"，文件本身走 upload(kind=sticker)。
// 点一下就直接发（和微信一致），不做"插入到输入框再发送"。

const stickers = ref<Sticker[]>([])
const stickerOpen = ref(false)
const stickerUploading = ref(false)
const stickerInput = ref<HTMLInputElement | null>(null)

async function loadStickers() {
  try {
    stickers.value = await stickerApi.list()
  } catch {
    // 拉取失败留着空面板，不阻断聊天
  }
}

function toggleStickerPanel() {
  stickerOpen.value = !stickerOpen.value
  if (stickerOpen.value) void loadStickers()
}

/**
 * 媒体发送统一入口：图片 / 语音 / 表情都要带上当前引用状态。
 *
 * 之前三处各自直接调 sendMedia，导致「先引用再发图」时引用被静默丢掉，
 * 而且引用条还挂在输入框上，用户以为引用发出去了。
 */

// ===== 文件上传 =====
// 任意文件走 upload(kind=file)，消息类型记作 file；文件名编码在 URL 的 ?name= 上，
// 这样渲染端不必新增字段也能显示原名（COS 的对象键只保留扩展名）。
const fileInput = ref<HTMLInputElement | null>(null)

function pickFile() {
  fileInput.value?.click()
}

async function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 允许连续选同一个文件
  const convId = convStore.currentConvId
  if (!file || !convId) return
  const maxFile = siteStore.config.maxFileMB || 20
  if (file.size > maxFile << 20) {
    void MessagePlugin.warning(t('message.fileTooLargeMB', { mb: maxFile }))
    return
  }
  activeUploads.value += 1
  try {
    const r = await mediaApi.upload('file', file, file.name)
    const sep = r.url.includes('?') ? '&' : '?'
    sendMediaMsg(convId, 'file', r.url + sep + 'name=' + encodeURIComponent(file.name))
  } catch {
    void MessagePlugin.error(t('message.fileUploadFailed'))
  } finally {
    activeUploads.value -= 1
  }
}

async function sendMediaMsg(
  convId: number,
  msgType: 'image' | 'audio' | 'sticker' | 'video' | 'file',
  url: string,
) {
  const pending = convStore.sendMedia(convId, msgType, url, {
    replyToId: convStore.replyTarget?.id || undefined,
  })
  convStore.setReplyTarget(null)
  // 媒体消息没有 @ 语义，清掉避免残留到下一次文本发送
  mentionIds.value = []
  mentionQuery.value = null
  return pending
}

function sendSticker(s: Sticker) {
  const convId = convStore.currentConvId
  if (!convId || !s.url) return
  sendMediaMsg(convId, 'sticker', s.url)
  stickerOpen.value = false
}

function pickStickerFile() {
  stickerInput.value?.click()
}

async function onStickerChange(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > 2 << 20) {
    void MessagePlugin.warning(t('message.stickerTooLarge'))
    return
  }
  stickerUploading.value = true
  try {
    const up = await mediaApi.upload('sticker', file, file.name)
    if (!stickers.value.some((s) => s.url === up.url)) {
      const row = await stickerApi.add(up.url)
      stickers.value = [row, ...stickers.value]
    }
  } catch (err) {
    void MessagePlugin.error(te(err))
  } finally {
    stickerUploading.value = false
  }
}

async function removeSticker(s: Sticker) {
  try {
    await stickerApi.remove(s.id)
    stickers.value = stickers.value.filter((x) => x.id !== s.id)
  } catch (err) {
    void MessagePlugin.error(te(err))
  }
}

// ===== 语音录制 =====
//
// 采用「点击开始 / 再点结束」而不是「按住说话」：
// 按住模式在移动端容易与页面滚动冲突，且手指滑出按钮就丢了。
const recording = ref(false)
const recSeconds = ref(0)
let recorder: MediaRecorder | null = null
let chunks: Blob[] = []
let recTimer: number | undefined
/** 组件卸载（切会话会重建整个消息区）导致的停止：录音作废，不再发送 */
let recordingCancelled = false
let recordStarting = false
let recordToken = 0
let composerUnmounted = false

const recLabel = computed(() => {
  const m = Math.floor(recSeconds.value / 60)
  const s = String(recSeconds.value % 60).padStart(2, '0')
  return `${m}:${s} | ${t('message.stopRecord')}`
})

function clearRecTimer() {
  if (recTimer !== undefined) {
    window.clearInterval(recTimer)
    recTimer = undefined
  }
}

async function toggleRecord() {
  if (recording.value) {
    recorder?.stop() // onstop 里统一收尾
    return
  }
  const convId = convStore.currentConvId
  if (!convId || uploading.value || recordStarting) return
  if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === 'undefined') {
    void MessagePlugin.warning(t('message.recordUnsupported'))
    return
  }

  recordStarting = true
  const token = ++recordToken
  let stream: MediaStream
  try {
    stream = await navigator.mediaDevices.getUserMedia({ audio: true })
  } catch (err) {
    recordStarting = false
    void MessagePlugin.error(t(`call.${classifyMediaError(err)}` as 'message.micDenied'))
    return
  } finally {
    recordStarting = false
  }
  // 等待授权期间组件已卸载、切到别的会话或开启了新的录音：释放麦克风并放弃本次录音。
  if (composerUnmounted || token !== recordToken || convStore.currentConvId !== convId) {
    stream.getTracks().forEach((tr) => tr.stop())
    return
  }

  chunks = []
  recorder = new MediaRecorder(stream)
  recorder.ondataavailable = (ev) => {
    if (ev.data.size > 0) chunks.push(ev.data)
  }
  recordingCancelled = false
  recorder.onstop = async () => {
    stream.getTracks().forEach((tr) => tr.stop())
    clearRecTimer()
    recording.value = false

    // 卸载时被动停止：直接丢弃，否则这段录音会被发到上一个会话
    if (recordingCancelled) {
      recordingCancelled = false
      chunks = []
      return
    }

    const type = recorder?.mimeType || 'audio/webm'
    const blob = new Blob(chunks, { type })
    if (recSeconds.value < 1 || blob.size < 1024) {
      void MessagePlugin.warning(t('message.recordTooShort'))
      return
    }
    activeUploads.value += 1
    try {
      const r = await mediaApi.upload('audio', blob, 'voice.webm')
      sendMediaMsg(convId, 'audio', r.url)
    } catch (err) {
      void MessagePlugin.error(te(err))
    } finally {
      activeUploads.value -= 1
    }
  }

  recorder.start()
  recording.value = true
  recSeconds.value = 0
  recTimer = window.setInterval(() => {
    recSeconds.value += 1
    // 60 秒自动停止，避免无声录制把文件撑大
    if (recSeconds.value >= 60) recorder?.stop()
  }, 1000)
}

onBeforeUnmount(() => {
  composerUnmounted = true
  recordToken += 1
  clearRecTimer()
  if (recording.value) {
    recordingCancelled = true
    recorder?.stop()
    recording.value = false
  }
})

function onInput() {
  if (!convStore.currentConvId) return
  const now = Date.now()
  if (now - lastTypingAt.value > 2000) {
    lastTypingAt.value = now
    convStore.sendTyping(convStore.currentConvId)
  }
  detectMention()
}

async function send() {
  const content = text.value.trim()
  const convId = convStore.currentConvId
  if (!content || !convId || !canSpeak.value) return
  // 编辑模式：只提交正文，引用 / @ / 转发语义保持不变
  if (editing.value) {
    const editId = editing.value.id
    const ok = await convStore.editMessage(editId, content)
    if (!ok) {
      void MessagePlugin.error(t('message.editFailed'))
      return
    }
    // 异步期间用户可能已切换编辑目标：只在仍编辑同一条时收尾。
    if (editing.value?.id !== editId) return
    convStore.setEditingMessage(null)
    text.value = ''
    return
  }
  // Agent 模式：prompt 仍以调用者消息落库，回复走流式气泡
  const agent = activeAgent.value
  if (agent) {
    const ok = agentDisabled.value
      ? convStore.sendAgentLocal(
          convId,
          { id: agent.id, name: agent.name, avatarColor: agent.avatarColor },
          content,
        )
      : convStore.sendAgent(convId, agent.id, content)
    if (!ok) {
      void MessagePlugin.warning(t('agent.sendFailed'))
      return
    }
    text.value = ''
    mentionIds.value = []
    mentionQuery.value = null
    convStore.setReplyTarget(null)
    return
  }
  // 只保留文本里仍然存在的 @：选了人之后又把「@昵称」删掉的，不该还提醒对方
  const activeMentions = mentionIds.value.filter((id) => {
    const name = convStore.memberNickname(convId, id)
    return name !== '' && content.includes(`@${name}`)
  })
  convStore.sendText(convId, content, {
    replyToId: convStore.replyTarget?.id || undefined,
    mentions: activeMentions.length ? activeMentions : undefined,
  })
  text.value = ''
  mentionIds.value = []
  mentionQuery.value = null
  convStore.setReplyTarget(null)
}

// ===== 引用 =====

/** 引用条上的名字：自己显示「我」，别人查成员缓存 */
const replyName = computed(() => {
  const r = convStore.replyTarget
  if (!r) return ''
  if (r.senderId === auth.user?.id) return t('message.quoteMe')
  const convId = convStore.currentConvId
  return (convId ? convStore.memberNickname(convId, r.senderId) : '') || '…'
})

const replyText = computed(() => {
  const r = convStore.replyTarget
  if (!r) return ''
  if (r.msgType === 'image') return t('message.quoteImage')
  if (r.msgType === 'audio') return t('message.quoteAudio')
  // 与消息列表里的引用块保持一致，否则引用表情时这里会显示一串 /uploads/... 地址
  if (r.msgType === 'sticker') return t('message.quoteSticker')
  return [...r.content].slice(0, 40).join('')
})

// ===== @ 提醒 =====

const mentionIds = ref<number[]>([])
/** null = 未在输入 @；'' = 刚打 @ 还没输入名字 */
const mentionQuery = ref<string | null>(null)

const mentionCandidates = computed(() => {
  const q = mentionQuery.value
  const convId = convStore.currentConvId
  // @ 只对群聊有意义
  if (q === null || !convId || convStore.currentConv?.type !== 2) return []
  const kw = q.trim().toLowerCase()
  return (convStore.membersByConv[convId] ?? [])
    .filter((m) => m.user.id !== auth.user?.id)
    .filter((m) => !kw || m.user.nickname.toLowerCase().includes(kw))
    .slice(0, 8)
})

/** 光标前是否是「@xxx」形式：只认最后一个 @ 且不含空格 */
function detectMention() {
  if (convStore.currentConv?.type !== 2) {
    mentionQuery.value = null
    return
  }
  const el = inputRef.value
  const pos = el?.selectionStart ?? text.value.length
  const before = text.value.slice(0, pos)
  const m = /@([^\s@]{0,12})$/.exec(before)
  mentionQuery.value = m ? (m[1] ?? '') : null
  // 成员缓存可能已被 conv_change 清掉（群里刚加过人），这里按需补拉一次
  const convId = convStore.currentConvId
  if (m && convId && !convStore.membersByConv[convId]) void convStore.loadMembers(convId)
}

function pickMention(m: ConversationMember) {
  const el = inputRef.value
  const pos = el?.selectionStart ?? text.value.length
  const before = text.value.slice(0, pos)
  const match = /@([^\s@]{0,12})$/.exec(before)
  if (!match) return
  const start = pos - match[0].length
  const inserted = `@${m.user.nickname} `
  text.value = text.value.slice(0, start) + inserted + text.value.slice(pos)
  if (!mentionIds.value.includes(m.user.id)) mentionIds.value = [...mentionIds.value, m.user.id]
  mentionQuery.value = null
  void nextTick(() => {
    el?.focus()
    const p = start + inserted.length
    el?.setSelectionRange(p, p)
  })
}

function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' || e.shiftKey) return
  if (e.isComposing || composing.value) return
  e.preventDefault()
  send()
}
</script>

<template>
  <footer class="mc-composer">
    <UploadProgressStack />
    <div class="mc-composer__box">
      <!-- 禁言提示：到期自动恢复，无需手动操作 -->
      <div v-if="mutedUntil" class="mc-composer__mute">
        {{ t('group.mutedHint', { time: fmtMuted(mutedUntil) }) }}
      </div>
      <div v-else-if="muteAllActive" class="mc-composer__mute">
        {{ t('group.muteAllHint') }}
      </div>

      <!-- 编辑态：提示当前正在改哪条消息，取消后清空输入 -->
      <div v-if="editing" class="mc-composer__edit">
        <span class="mc-composer__edit-label">{{ t('message.editing') }}</span>
        <button
          type="button"
          class="mc-composer__quote-close"
          :aria-label="t('common.cancel')"
          @click="cancelEdit"
        >
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M6 6l12 12M18 6L6 18"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
            />
          </svg>
        </button>
      </div>

      <!-- 引用条：右键「引用」后出现，发送/取消即消失 -->
      <div v-if="convStore.replyTarget" class="mc-composer__quote">
        <span class="mc-composer__quote-name">{{ replyName }}：</span>
        <span class="mc-composer__quote-text">{{ replyText }}</span>
        <button
          type="button"
          class="mc-composer__quote-close"
          :aria-label="t('common.cancel')"
          @click="convStore.setReplyTarget(null)"
        >
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M6 6l12 12M18 6L6 18"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
            />
          </svg>
        </button>
      </div>

      <!-- 表情面板：点表情按钮展开，点一下直接发送 -->
      <div v-if="stickerOpen" class="mc-composer__sticker">
        <div class="mc-composer__sticker-head">
          <span class="mc-composer__sticker-title">{{ t('message.stickers') }}</span>
          <button
            type="button"
            class="mc-composer__sticker-add"
            :disabled="stickerUploading"
            @click="pickStickerFile"
          >
            {{ stickerUploading ? t('message.uploading') : t('message.addSticker') }}
          </button>
        </div>

        <div v-if="stickers.length" class="mc-composer__sticker-grid">
          <button
            v-for="s in stickers"
            :key="s.id"
            type="button"
            class="mc-composer__sticker-item"
            :title="t('message.stickerDeleteHint')"
            @click="sendSticker(s)"
            @contextmenu.prevent="removeSticker(s)"
          >
            <img :src="s.url" alt="" decoding="async" />
          </button>
        </div>
        <p v-else class="mc-composer__sticker-empty text-placeholder">
          {{ t('message.stickerEmpty') }}
        </p>
      </div>

      <!-- @ 选人：输入 @ 后浮在输入框上方 -->
      <div v-if="mentionCandidates.length" class="mc-composer__mention" role="listbox">
        <button
          v-for="m in mentionCandidates"
          :key="m.user.id"
          type="button"
          class="mc-composer__mention-item"
          role="option"
          :aria-selected="false"
          @click="pickMention(m)"
        >
          <AvatarBadge
            :name="m.user.nickname"
            :src="m.user.avatar"
            :color="m.user.avatarColor"
            :size="22"
          />
          <span class="mc-composer__mention-name">{{ m.user.nickname }}</span>
        </button>
      </div>

      <!-- Agent 模式提示：发送后清空正文但保持选中，便于连续追问 -->
      <div v-if="activeAgent" class="mc-composer__agent-chip">
        <span class="mc-composer__agent-dot" aria-hidden="true" />
        <span>
          {{
            agentDisabled
              ? t('agent.currentLocal', { name: activeAgent.name })
              : t('agent.current', { name: activeAgent.name })
          }}
        </span>
        <button
          type="button"
          class="mc-composer__agent-chip-close"
          :aria-label="t('common.cancel')"
          @click="activeAgentId = null"
        >
          ×
        </button>
      </div>

      <textarea
        ref="inputRef"
        v-model="text"
        class="mc-composer__input"
        :placeholder="editing ? t('message.editPlaceholder') : t('message.composerPlaceholder')"
        :maxlength="maxMessageLength"
        :disabled="!canSpeak"
        rows="1"
        @keydown="onKeydown"
        @input="onInput"
        @compositionstart="composing = true"
        @compositionend="composing = false"
      />
      <div class="mc-composer__footer">
        <div class="mc-composer__tools">
          <!-- 加密会话提示：文字消息加密，媒体/文件按明文链接传输 -->
          <button
            v-if="convEncrypted"
            type="button"
            class="mc-composer__e2ee"
            :class="{ 'is-clickable': canRotateKey }"
            :disabled="!canRotateKey || rotatingKey"
            :title="canRotateKey ? t('e2ee.rotateKeyHint') : t('e2ee.mediaPlainHint')"
            :aria-label="canRotateKey ? t('e2ee.rotateKeyHint') : t('e2ee.mediaPlainHint')"
            @click="rotateE2EEKey"
          >
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect
                x="5"
                y="11"
                width="14"
                height="9"
                rx="2"
                stroke="currentColor"
                stroke-width="1.6"
              />
              <path
                d="M8 11V8a4 4 0 0 1 8 0v3"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
              />
            </svg>
          </button>
          <!-- Agent：选择当前会话已绑定的 Agent；未绑定/加密会话时禁用或引导管理 -->
          <UiPopup
            v-model:visible="agentOpen"
            placement="top-right"
            :min-width="250"
            :label="t('agent.title')"
          >
            <button
              type="button"
              class="mc-tool"
              :class="{ 'is-active': agentOpen || !!activeAgent }"
              :disabled="!canSpeak"
              :title="agentDisabled ? t('agent.onDeviceHint') : t('agent.pick')"
              :aria-label="agentDisabled ? t('agent.onDeviceHint') : t('agent.pick')"
            >
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                <rect
                  x="4"
                  y="7"
                  width="16"
                  height="12"
                  rx="4"
                  stroke="currentColor"
                  stroke-width="1.6"
                />
                <path
                  d="M12 3v4M9 12h.01M15 12h.01"
                  stroke="currentColor"
                  stroke-width="1.8"
                  stroke-linecap="round"
                />
                <path
                  d="M9.5 16h5"
                  stroke="currentColor"
                  stroke-width="1.5"
                  stroke-linecap="round"
                />
              </svg>
            </button>
            <template #content>
              <div class="mc-composer__agents">
                <div class="mc-composer__agents-head">
                  <span>{{ t('agent.title') }}</span>
                  <button
                    type="button"
                    class="mc-composer__agents-manage"
                    @click="openAgentManager"
                  >
                    {{ t('agent.manage') }}
                  </button>
                </div>
                <p v-if="agentDisabled" class="mc-composer__agents-empty text-placeholder">
                  {{ t('agent.onDeviceHint') }}
                </p>
                <button
                  v-for="a in boundAgents"
                  :key="a.id"
                  type="button"
                  class="mc-composer__agent-item"
                  :class="{ 'is-active': activeAgentId === a.id }"
                  @click="selectAgent(a)"
                >
                  <AvatarBadge :name="a.name" :color="a.avatarColor" :size="22" />
                  <span class="mc-composer__agent-name">{{ a.name }}</span>
                  <span v-if="activeAgentId === a.id" class="mc-composer__agent-check">✓</span>
                </button>
                <p v-if="!boundAgents.length" class="mc-composer__agents-empty text-placeholder">
                  {{ t('agent.none') }}
                </p>
              </div>
            </template>
          </UiPopup>
          <!-- 图片 -->
          <button
            type="button"
            class="mc-tool"
            :disabled="uploading || recording || !!editing || !canSpeak"
            :title="t('message.uploadFile')"
            :aria-label="t('message.uploadFile')"
            @click="pickFile"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <path
                d="M12 5v14M5 12h14"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
              />
            </svg>
          </button>
          <button
            type="button"
            class="mc-tool"
            :disabled="uploading || recording || !!editing || !canSpeak"
            :title="t('message.sendImage')"
            :aria-label="t('message.sendImage')"
            @click="pickImage"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect
                x="3"
                y="4.5"
                width="18"
                height="15"
                rx="2.5"
                stroke="currentColor"
                stroke-width="1.6"
              />
              <circle cx="8.5" cy="10" r="1.6" fill="currentColor" />
              <path
                d="M4 17.5l4.8-4.3a2 2 0 0 1 2.7 0L20 20"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
              />
            </svg>
          </button>
          <!-- 视频 -->
          <button
            type="button"
            class="mc-tool"
            :disabled="uploading || recording || !!editing || !canSpeak"
            :title="t('message.sendVideo')"
            :aria-label="t('message.sendVideo')"
            @click="pickVideo"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect
                x="3"
                y="6"
                width="12"
                height="12"
                rx="2.5"
                stroke="currentColor"
                stroke-width="1.6"
              />
              <path
                d="M15 10.6l4.1-2.3a.8.8 0 0 1 1.2.7v6a.8.8 0 0 1-1.2.7L15 13.4"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linejoin="round"
              />
            </svg>
          </button>
          <!-- 表情 -->
          <button
            type="button"
            class="mc-tool"
            :class="{ 'is-active': stickerOpen }"
            :disabled="uploading || recording || !!editing || !canSpeak"
            :title="t('message.stickers')"
            :aria-label="t('message.stickers')"
            :aria-expanded="stickerOpen"
            @click="toggleStickerPanel"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <circle cx="12" cy="12" r="8.5" stroke="currentColor" stroke-width="1.6" />
              <circle cx="9" cy="10" r="1.1" fill="currentColor" />
              <circle cx="15" cy="10" r="1.1" fill="currentColor" />
              <path
                d="M8.4 14.2c.9 1.3 2.1 2 3.6 2s2.7-.7 3.6-2"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
              />
            </svg>
          </button>
          <!-- 语音 -->
          <button
            type="button"
            class="mc-tool"
            :class="{ 'is-recording': recording }"
            :disabled="uploading || !!editing || !canSpeak"
            :title="recording ? t('message.stopRecord') : t('message.sendVoice')"
            :aria-label="recording ? t('message.stopRecord') : t('message.sendVoice')"
            @click="toggleRecord"
          >
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect
                x="9"
                y="3"
                width="6"
                height="11"
                rx="3"
                stroke="currentColor"
                stroke-width="1.6"
              />
              <path
                d="M5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v3"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
              />
            </svg>
          </button>

          <span v-if="recording" class="mc-composer__rec">
            <i class="mc-composer__dot" />{{ recLabel }}
          </span>
          <span v-else-if="uploading" class="mc-composer__hint text-placeholder">
            {{ t('message.uploading') }}
          </span>
          <!-- 完整说明放 title，行内只留不会截断的短提示（面板窄时 "Enter 发送 · Shift..." 会断成两截） -->
          <span v-else class="mc-composer__hint text-placeholder" :title="t('message.sendHint')">
            {{ t('message.sendHintShort') }}
          </span>
        </div>

        <input
          ref="imageInput"
          type="file"
          accept="image/png,image/jpeg,image/webp,image/gif"
          class="mc-composer__file"
          @change="onImageChange"
        />
        <input
          ref="videoInput"
          type="file"
          accept="video/mp4,video/webm,video/quicktime,video/x-m4v"
          class="mc-composer__file"
          @change="onVideoChange"
        />
        <input
          ref="stickerInput"
          type="file"
          accept="image/png,image/jpeg,image/webp,image/gif"
          class="mc-composer__file"
          @change="onStickerChange"
        />
        <input ref="fileInput" type="file" class="mc-composer__file" @change="onFileChange" />

        <div class="mc-composer__right">
          <span
            v-if="text.length"
            class="mc-composer__count text-placeholder num"
            :class="{ 'is-near-limit': text.length >= maxMessageLength * 0.9 }"
          >
            {{ text.length }}/{{ maxMessageLength }}
          </span>
          <UiButton
            theme="primary"
            size="small"
            :disabled="!text.trim() || !canSpeak"
            @click="send"
          >
            {{ editing ? t('common.save') : t('message.send') }}
          </UiButton>
        </div>
      </div>
    </div>
    <AgentManagerDialog
      v-if="managerOpen"
      v-model:visible="managerOpen"
      :conv-id="myConvId"
      :preset="agents.managerPreset"
    />
    <AgentApprovalDialog
      v-if="pendingApproval"
      :approval="pendingApproval"
      @decision="onApprovalDecision"
    />
  </footer>
</template>

<style scoped>
.mc-composer {
  flex-shrink: 0;
  border-top: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
  padding: 12px 20px 16px;
}

/* 输入区做成一块完整的输入面板，聚焦时整块响应，而不是只给底边变色 */
.mc-composer__box {
  position: relative;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  padding: 12px 14px 10px;
  box-shadow: var(--mc-shadow-1);
  transition:
    border-color var(--mc-dur-fast) var(--mc-ease-out),
    box-shadow var(--mc-dur-fast) var(--mc-ease-out);
}

/* ===== 禁言提示 ===== */
.mc-composer__mute {
  margin-bottom: 8px;
  padding: 5px 9px;
  border-left: 2px solid var(--td-error-color);
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  font-size: var(--mc-fs-sm);
  line-height: 1.4;
  color: var(--td-error-color);
}

/* ===== 编辑态 ===== */
.mc-composer__edit {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  padding: 5px 9px;
  border-left: 2px solid var(--td-warning-color);
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  font-size: var(--mc-fs-sm);
  line-height: 1.4;
}

.mc-composer__edit-label {
  flex: 1;
  min-width: 0;
  color: var(--td-text-color-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* ===== 引用条 ===== */
.mc-composer__quote {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-bottom: 8px;
  padding: 5px 9px;
  border-left: 2px solid var(--td-brand-color);
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  font-size: var(--mc-fs-sm);
  line-height: 1.4;
}

.mc-composer__quote-name {
  flex-shrink: 0;
  color: var(--td-brand-color);
}

.mc-composer__quote-text {
  flex: 1;
  min-width: 0;
  color: var(--td-text-color-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-composer__quote-close {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: var(--td-text-color-placeholder);
  cursor: pointer;
}

.mc-composer__quote-close:hover {
  background: var(--td-bg-color-container-hover);
  color: var(--td-text-color-primary);
}

/* ===== @ 选人浮层 ===== */
.mc-composer__mention {
  position: absolute;
  left: 12px;
  right: 12px;
  bottom: calc(100% + 6px);
  z-index: 20;
  max-height: 208px;
  overflow-y: auto;
  padding: 4px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--mc-material);
  backdrop-filter: var(--mc-blur);
  box-shadow: var(--mc-elev-2);
}

.mc-composer__mention-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font: inherit;
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-primary);
  text-align: left;
  cursor: pointer;
}

.mc-composer__mention-item:hover {
  background: var(--td-bg-color-container-hover);
}

.mc-composer__mention-name {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 表情按钮的「展开中」态：和录音一样给个底色，表明面板由它控制 */
.mc-tool.is-active {
  color: var(--td-brand-color);
  background: color-mix(in srgb, var(--td-brand-color) 14%, transparent);
}

/* ===== 表情面板 ===== */
.mc-composer__sticker {
  position: absolute;
  left: 12px;
  right: 12px;
  bottom: calc(100% + 6px);
  z-index: 20;
  padding: 10px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--mc-material);
  backdrop-filter: var(--mc-blur);
  box-shadow: var(--mc-elev-2);
}

.mc-composer__sticker-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
}

.mc-composer__sticker-title {
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-composer__sticker-add {
  padding: 3px 8px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font: inherit;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-primary);
  cursor: pointer;
  transition: background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-composer__sticker-add:hover:not(:disabled) {
  background: var(--td-bg-color-container-hover);
}

.mc-composer__sticker-add:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.mc-composer__sticker-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(64px, 1fr));
  gap: 6px;
  max-height: 208px;
  overflow-y: auto;
}

.mc-composer__sticker-item {
  display: flex;
  align-items: center;
  justify-content: center;
  aspect-ratio: 1;
  padding: 4px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  cursor: pointer;
  transition: background-color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-composer__sticker-item:hover {
  background: var(--td-bg-color-container-hover);
}

.mc-composer__sticker-item img {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
}

.mc-composer__sticker-empty {
  margin: 12px 0;
  font-size: var(--mc-fs-sm);
  text-align: center;
}

.mc-composer__box:focus-within {
  border-color: var(--td-brand-color);
  box-shadow: 0 0 0 3px var(--mc-selection);
}

.mc-composer__input {
  display: block;
  width: 100%;
  min-height: 24px;
  max-height: 144px;
  border: none;
  /* 聚焦态由外层 composer 的 focus-within 描边承担，故去默认轮廓 */
  outline: none;
  resize: none;
  overflow-y: auto;
  background: transparent;
  color: var(--td-text-color-primary);
  caret-color: var(--td-brand-color);
  font-family: inherit;
  font-size: 14px;
  line-height: 1.6;
}

.mc-composer__input::placeholder {
  color: var(--td-text-color-placeholder);
}

.mc-composer__footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-top: 8px;
  font-size: 12px;
}

/* ===== 工具按钮（图片 / 语音）===== */
.mc-composer__tools {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.mc-composer__e2ee {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--td-text-color-placeholder);
  cursor: help;
}

.mc-composer__e2ee.is-clickable {
  cursor: pointer;
}

.mc-composer__e2ee.is-clickable:hover {
  color: var(--td-text-color-primary);
}

.mc-tool {
  width: 26px;
  height: 26px;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: var(--td-text-color-secondary);
  cursor: pointer;
  transition:
    background-color var(--mc-dur-instant) var(--mc-ease-out),
    color var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-tool:hover:not(:disabled) {
  background: var(--td-bg-color-container-hover);
  color: var(--td-text-color-primary);
}

.mc-tool:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.mc-tool.is-recording {
  color: var(--td-error-color);
  background: color-mix(in srgb, var(--td-error-color) 14%, transparent);
}

.mc-composer__file {
  display: none;
}

.mc-composer__rec {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--mc-fs-sm);
  color: var(--td-error-color);
  white-space: nowrap;
}

.mc-composer__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentcolor;
  animation: mc-rec-pulse 1s ease-in-out infinite;
}

@keyframes mc-rec-pulse {
  50% {
    opacity: 0.25;
  }
}

@media (prefers-reduced-motion: reduce) {
  .mc-composer__dot {
    animation: none;
  }
}

.mc-composer__hint {
  font-size: var(--mc-fs-sm);
  white-space: nowrap;
  /* 不允许被右侧「字数 + 发送」挤压截断（之前会显示成 "Enter 发送 · Sh..."） */
  flex-shrink: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-composer__right {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}

.mc-composer__count {
  font-size: 11px;
  animation: mc-fade-in var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-composer__count.is-near-limit {
  color: var(--td-error-color);
}

@media (max-width: 767px) {
  .mc-composer {
    padding: 8px 12px 10px;
  }

  .mc-composer__hint {
    display: none;
  }

  .mc-composer__footer {
    justify-content: flex-end;
    gap: 8px;
  }

  /* 工具行：手机上 6 个工具 + 发送在 320px 宽里放不下，
     旧实现会直接溢出、最后几个工具压在「发送」上。
     这里允许横向滚动（隐藏滚动条），小于 480 再收一档间距，390 以上一般无需滚动。 */
  .mc-composer__tools {
    gap: 6px;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .mc-composer__tools::-webkit-scrollbar {
    display: none;
  }

  .mc-composer__tools > * {
    flex-shrink: 0;
  }

  /* iOS Safari 聚焦 font-size < 16px 的输入框会整页放大（而且失焦不还原）。
     这里是全应用最常用的输入框，单独提到 16px；行高同步收紧避免气泡变高。 */
  .mc-composer__input {
    font-size: 16px;
    line-height: 1.5;
  }
}

@media (prefers-reduced-motion: reduce) {
  .mc-composer__box {
    transition: none;
  }
}

@media (max-width: 479px) {
  .mc-composer__tools {
    gap: 2px;
  }
}

/* ===== Agent 选择器 ===== */

.mc-composer__agents {
  min-width: 250px;
  padding: 8px;
}

.mc-composer__agents-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 2px 4px 8px;
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.mc-composer__agents-manage {
  padding: 2px 4px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--td-brand-color);
  font-size: 12px;
  cursor: pointer;
}

.mc-composer__agents-manage:hover {
  background: var(--td-brand-color-light);
}

.mc-composer__agents-empty {
  padding: 6px 4px 8px;
  font-size: 12px;
}

.mc-composer__agent-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: var(--td-text-color-primary);
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}

.mc-composer__agent-item:hover,
.mc-composer__agent-item.is-active {
  background: var(--td-brand-color-light);
}

.mc-composer__agent-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-composer__agent-check {
  color: var(--td-brand-color);
}

.mc-composer__agent-chip {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 6px;
  padding: 4px 8px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  font-size: 12px;
}

.mc-composer__agent-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--td-brand-color);
}

.mc-composer__agent-chip-close {
  margin-left: auto;
  padding: 0 2px;
  border: none;
  background: transparent;
  color: inherit;
  font-size: 14px;
  line-height: 1;
  cursor: pointer;
}
</style>

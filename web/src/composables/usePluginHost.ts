/**
 * 插件宿主（§8 方案 A：描述式 UI）
 *
 * 运行模型：每个启用的插件一个 sandbox iframe（allow-scripts，无 same-origin），
 * srcdoc 内注入 SDK + 插件代码。插件通过 postMessage 与本桥接层通信：
 *  - 沙箱 -> 主站：{ __mc: 'call', callId, api, args } / { __mc: 'renderResult', callId, desc }（均带 tk 身份令牌）
 *  - 主站 -> 沙箱：{ __mc: 'result', callId, ok, data } / { __mc: 'event', event, payload } / { __mc: 'render', callId, msgType, payload }
 *
 * 插件入口约定：代码中定义 `function __mcActivate(api) { ... }`，由引导器注入 api 后调用。
 * 所有 UI 一律以描述 JSON 表达，主站仅用白名单组件渲染；桥接层按 manifest 权限与
 * allowed_hosts 双重白名单放行，插件拿不到 JWT、碰不到主站 window 与其他插件。
 */
import { reactive, readonly } from 'vue'

import { notice } from '@/lib/notice'

import type { PageDesc, Plugin, PanelDesc, ServerFrame } from '@/types/proto'
import {
  aiApi,
  convApi,
  mediaApi,
  moderationApi,
  pluginApi,
  pluginDataApi,
  searchApi,
  userApi,
  type AIMessage,
} from '@/api'
import { uuid } from '@/core/network/uuid'
import { useAuthStore } from '@/stores/auth'
import { useConversationsStore } from '@/stores/conversations'
import { useFavoritesStore } from '@/stores/favorites'
import { usePluginsStore } from '@/stores/plugins'
import { useWsStore } from '@/stores/ws'
// 内核子模块：声明式 UI 校验 / 权限映射 / 沙箱引导，各自单一职责（见 ./plugin/）
import { validatePage, validatePanel, validateRenderDesc } from './plugin/uiDesc'
import { API_PERMISSION, EVENT_PERMISSION } from './plugin/permissions'
import { bootHtml, isForbiddenHost } from './plugin/sandbox'
import { copyText } from './clipboard'

// 公共校验函数保持原有导出面（外部如有引用不受拆分影响）
export { validateUIDesc, validatePanel, validatePage } from './plugin/uiDesc'

// ===== allowed_hosts 匹配 =====

function hostAllowed(hostname: string, patterns: string[]): boolean {
  // 双保险：本站主机名一律不放行代理。服务端会给每个登录响应种 mc_auth Cookie
  //（/uploads 走 Cookie 鉴权），声明了本站域名的插件可借宿主代理借用户身份读文件；
  // fetch 侧已 credentials:'omit'，这里按主机名再兜一道（Cookie 不分端口，比 origin 更严）
  if (hostname.toLowerCase() === window.location.hostname.toLowerCase()) return false
  // 本机 / 私网 / IP 字面量即使写进了清单也不放行：请求由宿主页面直接发出，
  // 等于把用户的网络位置借给插件扫描内网。历史安装记录可能已含这类域名，
  // 因此不能只靠安装时的 ValidHost 校验，运行时必须再挡一次。
  if (isForbiddenHost(hostname)) return false
  return patterns.some((p) => {
    const pat = p.trim().toLowerCase()
    if (!pat) return false
    if (pat.startsWith('*.')) {
      const suffix = pat.slice(1) // ".example.com"
      return hostname === pat.slice(2) || hostname.endsWith(suffix)
    }
    return hostname === pat
  })
}

// ===== 权限映射（§8.3） =====

/** 只含定位信息的消息摘要：未声明 message:read 的插件只能拿到这些 */
function messageMeta(message: unknown): Record<string, unknown> | null {
  if (!message || typeof message !== 'object') return null
  const m = message as Record<string, unknown>
  return {
    id: m.id,
    conversationId: m.conversationId,
    senderId: m.senderId,
    msgType: m.msgType,
    createdAt: m.createdAt,
    isRecalled: m.isRecalled,
  }
}

/** 插件注册的消息动作（右键菜单项） */
export interface PluginMessageAction {
  pluginId: number
  pluginName: string
  id: string
  label: string
}

// ===== 运行时 =====

interface Runtime {
  plugin: Plugin
  iframe: HTMLIFrameElement
  /** 文档身份令牌：srcdoc 引导文档持有，沙箱每条出站消息都要带回 */
  token: string
  /** 当前 iframe 文档是否通过身份校验：每次 load 后置 false，收到合法 pong 才恢复 */
  verified: boolean
  /** pong 校验定时器：超时说明当前文档已不是原插件（自导航/损坏），卸载整个 runtime */
  verifyTimer: ReturnType<typeof setTimeout> | null
  rendererTypes: Set<string>
  /** 该插件当前在途的宿主调用数：超限拒绝，防止一个插件并发打满宿主 */
  inFlight: number
  renderSeq: number
  pendingRenders: Map<number, { resolve: (d: PanelDesc) => void; reject: (e: Error) => void }>
  /** window message 监听器：卸载运行时必须解绑，否则泄漏 */
  onMessage: (ev: MessageEvent) => void
  /** 插件通过 theme.apply 改过的 --td-* 变量及其原值：停用时要还原 */
  themeVars: Map<string, string>
}

interface PluginHostState {
  started: boolean
  panels: Record<number, PanelDesc> // pluginId -> panel desc
  /** pluginId -> 该插件注册的全站页面（SDK v3，同 id 覆盖） */
  pages: Record<number, PageDesc[]>
  /** pluginId -> 该插件注册的右键菜单动作 */
  actions: Record<number, Array<{ id: string; label: string }>>
}

function storageKey(pluginId: number, key: string) {
  return `mc_plug_${pluginId}_${key}`
}

const STORAGE_PREFIX = 'mc_plug_'
function storagePrefix(pluginId: number) {
  return `${STORAGE_PREFIX}${pluginId}_`
}

/** 插件可见的会话摘要：只给定位字段，不带未读 / 预览正文 / 头像等隐私数据。 */
function convBrief(c: { id: number; type: number; name?: string | null; peer?: { nickname?: string } | null; memberCount: number }) {
  return {
    id: c.id,
    type: c.type,
    name: c.name ?? '',
    peerNickname: c.peer?.nickname ?? '',
    memberCount: c.memberCount,
  }
}

/** 正整数 id 闸门：插件传来的任何 id 都必须先过这里，杜绝负数/小数/字符串注入 */
function positiveId(v: unknown): number {
  const n = Number(v)
  return Number.isInteger(n) && n > 0 ? n : 0
}

/** 短文本闸门：按上限截断（name ≤60、content ≤8000），避免插件塞超长请求 */
function boundedText(v: unknown, max: number): string {
  return String(v ?? '').slice(0, max)
}

/** 上传种类白名单：与 mediaApi.upload 的 kind 参数逐项对应 */
const UPLOAD_KINDS = ['image', 'audio', 'sticker', 'file', 'video'] as const

/** 插件宿主侧资源边界：单个插件不能把主站内存/存储/请求队列打满 */
const STORAGE_KEY_MAX = 120
const STORAGE_MAX_KEYS = 500
const STORAGE_TOTAL_MAX = 256 * 1024
const RENDERER_TYPE_MAX = 50
const THEME_VAR_MAX = 64
const REQUEST_TIMEOUT_MS = 15_000
const REQUEST_BODY_MAX = 1024 * 1024
const REQUEST_RESPONSE_MAX = 2 * 1024 * 1024
const MAX_INFLIGHT_CALLS = 32
const MSG_TYPE_RE = /^[a-z0-9_-]{1,32}$/

function validStorageKey(raw: unknown): string | null {
  const key = String(raw ?? '')
  if (!key || key.length > STORAGE_KEY_MAX) return null
  return key
}

function createHost() {
  const state = reactive<PluginHostState>({ started: false, panels: {}, pages: {}, actions: {} })
  const runtimes = new Map<number, Runtime>()
  let offFrame: (() => void) | null = null
  let startSeq = 0

  // ----- 消息桥 -----

  function handleSandboxMessage(runtime: Runtime, ev: MessageEvent) {
    if (ev.source !== runtime.iframe.contentWindow) return
    const m = ev.data as Record<string, unknown>
    if (!m || typeof m !== 'object' || !m.__mc) return
    // 文档身份校验：自导航后的新文档读不到引导期 token，一律拒收
    if (m.tk !== runtime.token) return
    // 能带对 token 说明原文档还在位：恢复投递，并取消「未确认即卸载」的定时器
    runtime.verified = true
    if (runtime.verifyTimer) {
      clearTimeout(runtime.verifyTimer)
      runtime.verifyTimer = null
    }
    if (m.__mc === 'pong') return

    if (m.__mc === 'call') {
      void executeCall(runtime, m.callId as number, m.api as string, (m.args as unknown[]) ?? [])
    } else if (m.__mc === 'renderResult') {
      const p = runtime.pendingRenders.get(m.callId as number)
      if (!p) return
      runtime.pendingRenders.delete(m.callId as number)
      if (m.error) p.reject(new Error(String(m.error)))
      else {
        const panel = validateRenderDesc(m.desc)
        if (panel) p.resolve(panel)
        else p.reject(new Error('invalid ui desc'))
      }
    } else if (m.__mc === 'ready') {
      if (m.error) console.warn(`[plugin:${runtime.plugin.name}] boot warning:`, m.error)
    }
  }

  /** 宿主 → 沙箱统一出口：文档身份未确认期间（load 后未 pong）暂停投递，
   * 防止自导航后的陌生文档继续收到结果与事件 payload（含消息正文） */
  function postToSandbox(runtime: Runtime, msg: Record<string, unknown>) {
    if (!runtime.verified) return
    runtime.iframe.contentWindow?.postMessage(msg, '*')
  }

  function reply(runtime: Runtime, callId: number, ok: boolean, data?: unknown, error?: string) {
    postToSandbox(runtime, { __mc: 'result', callId, ok, data, error })
  }

  async function executeCall(runtime: Runtime, callId: number, apiName: string, args: unknown[]) {
    const perm = API_PERMISSION[apiName]
    if (!perm || !runtime.plugin.permissions.includes(perm)) {
      reply(runtime, callId, false, undefined, `permission denied: ${apiName}`)
      return
    }
    if (runtime.inFlight >= MAX_INFLIGHT_CALLS) {
      reply(runtime, callId, false, undefined, 'too many pending calls')
      return
    }
    runtime.inFlight += 1
    try {
      switch (apiName) {
        case 'send': {
          const [convId, payload, msgType] = args as [number, unknown, string | undefined]
          const content = typeof payload === 'string' ? payload : JSON.stringify(payload)
          const type = String(msgType || 'text')
          const id = positiveId(convId)
          if (!id || typeof content !== 'string' || content.length > 48 * 1024 || !MSG_TYPE_RE.test(type)) {
            reply(runtime, callId, false, undefined, 'invalid message payload')
            break
          }
          useWsStore().send({
            type: 'chat',
            convId: id,
            clientMsgId: uuid(),
            content,
            msgType: type,
          })
          reply(runtime, callId, true)
          break
        }
        case 'registerMessageRenderer': {
          const type = String(args[0] ?? '').trim()
          if (!MSG_TYPE_RE.test(type)) {
            reply(runtime, callId, false, undefined, 'invalid message type')
            break
          }
          if (!runtime.rendererTypes.has(type) && runtime.rendererTypes.size >= RENDERER_TYPE_MAX) {
            reply(runtime, callId, false, undefined, `too many renderers (max ${RENDERER_TYPE_MAX})`)
            break
          }
          runtime.rendererTypes.add(type)
          reply(runtime, callId, true)
          break
        }
        case 'addSidePanel': {
          const panel = validatePanel(args[0])
          if (!panel) {
            reply(runtime, callId, false, undefined, 'invalid panel desc')
            return
          }
          state.panels[runtime.plugin.id] = panel
          reply(runtime, callId, true)
          break
        }
        case 'storage.get': {
          const key = validStorageKey(args[0])
          if (!key) {
            reply(runtime, callId, false, undefined, 'invalid storage key')
            break
          }
          reply(runtime, callId, true, localStorage.getItem(storageKey(runtime.plugin.id, key)))
          break
        }
        case 'storage.set': {
          const key = validStorageKey(args[0])
          const value = String(args[1] ?? '')
          if (!key) {
            reply(runtime, callId, false, undefined, 'invalid storage key')
            break
          }
          if (value.length > 64 * 1024) {
            reply(runtime, callId, false, undefined, 'storage value too large')
            break
          }
          // 每插件总量配额 256KB、最多 500 键：key 与 value 都计入配额，
          // 否则可用超长 key（value 为空）绕过总量限制把 localStorage 撑爆。
          const prefix = storagePrefix(runtime.plugin.id)
          let total = 0
          let count = 0
          let exists = false
          for (let i = 0; i < localStorage.length; i++) {
            const k = localStorage.key(i)
            if (!k?.startsWith(prefix)) continue
            const existingKey = k.slice(prefix.length)
            count += 1
            if (existingKey === key) {
              exists = true
              continue
            }
            total += existingKey.length + (localStorage.getItem(k) ?? '').length
          }
          if (!exists && count >= STORAGE_MAX_KEYS) {
            reply(runtime, callId, false, undefined, `too many storage keys (max ${STORAGE_MAX_KEYS})`)
            break
          }
          total += key.length + value.length
          if (total > STORAGE_TOTAL_MAX) {
            reply(runtime, callId, false, undefined, 'storage quota exceeded (256KB per plugin)')
            break
          }
          localStorage.setItem(storageKey(runtime.plugin.id, key), value)
          reply(runtime, callId, true)
          break
        }
        case 'storage.remove': {
          const key = validStorageKey(args[0])
          if (!key) {
            reply(runtime, callId, false, undefined, 'invalid storage key')
            break
          }
          localStorage.removeItem(storageKey(runtime.plugin.id, key))
          reply(runtime, callId, true)
          break
        }
        case 'storage.keys': {
          const prefix = storagePrefix(runtime.plugin.id)
          const keys: string[] = []
          for (let i = 0; i < localStorage.length; i++) {
            const k = localStorage.key(i)
            if (k?.startsWith(prefix)) keys.push(k.slice(prefix.length))
          }
          reply(runtime, callId, true, keys.sort().slice(0, STORAGE_MAX_KEYS))
          break
        }
        case 'request': {
          const url = String(args[0])
          const opts = (args[1] ?? {}) as { method?: string; headers?: Record<string, string>; body?: string }
          let parsed: URL
          try {
            parsed = new URL(url)
          } catch {
            reply(runtime, callId, false, undefined, 'invalid url')
            break
          }
          if (!['http:', 'https:'].includes(parsed.protocol) || !hostAllowed(parsed.hostname, runtime.plugin.allowedHosts)) {
            reply(runtime, callId, false, undefined, `host not allowed: ${parsed.hostname}`)
            break
          }
          const method = String(opts.method ?? 'GET').toUpperCase()
          if (!['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].includes(method)) {
            reply(runtime, callId, false, undefined, 'invalid request method')
            break
          }
          const requestBody = opts.body
          if (requestBody !== undefined && (typeof requestBody !== 'string' || requestBody.length > REQUEST_BODY_MAX)) {
            reply(runtime, callId, false, undefined, 'request body must be a string ≤1MB')
            break
          }
          const ctrl = new AbortController()
          const timer = setTimeout(() => ctrl.abort(), REQUEST_TIMEOUT_MS)
          try {
            const res = await fetch(url, {
              method,
              headers: opts.headers,
              body: requestBody,
              // 插件代理请求不带任何凭据：默认 same-origin 会把 mc_auth Cookie
              // 一起发给 allowed_hosts 里声明的本站域名
              credentials: 'omit',
              signal: ctrl.signal,
            })
            // 响应体上限 2MB：插件代理在宿主进程里读响应，无上限的话一个
            // allowed_hosts 指向的大文件就能把宿主内存打爆
            let text = ''
            if (res.body) {
              const reader = res.body.getReader()
              const chunks: Uint8Array[] = []
              let received = 0
              for (;;) {
                const { done, value } = await reader.read()
                if (done) break
                received += value.byteLength
                if (received > REQUEST_RESPONSE_MAX) {
                  await reader.cancel()
                  reply(runtime, callId, false, undefined, 'response too large (max 2MB)')
                  return
                }
                chunks.push(value)
              }
              const merged = new Uint8Array(received)
              let offset = 0
              for (const chunk of chunks) {
                merged.set(chunk, offset)
                offset += chunk.byteLength
              }
              text = new TextDecoder().decode(merged)
            } else {
              text = await res.text()
              if (text.length > REQUEST_RESPONSE_MAX) {
                reply(runtime, callId, false, undefined, 'response too large (max 2MB)')
                return
              }
            }
            let body: unknown = text
            try {
              body = JSON.parse(text)
            } catch {
              /* keep text */
            }
            reply(runtime, callId, true, { status: res.status, ok: res.ok, body })
          } catch (e) {
            reply(
              runtime,
              callId,
              false,
              undefined,
              ctrl.signal.aborted ? 'request timeout' : String((e as Error)?.message ?? e),
            )
          } finally {
            clearTimeout(timer)
          }
          break
        }
        case 'theme.apply': {
          const vars = args[0] as Record<string, unknown>
          if (!vars || typeof vars !== 'object') {
            reply(runtime, callId, false, undefined, 'invalid css vars')
            break
          }
          const entries = Object.entries(vars)
          if (entries.length > THEME_VAR_MAX) {
            reply(runtime, callId, false, undefined, `too many css vars (max ${THEME_VAR_MAX})`)
            break
          }
          for (const [k, v] of entries) {
            // 仅放行 --td-* 设计令牌（项目自有令牌层），杜绝任意 CSS 注入
            if (typeof k === 'string' && k.length <= 64 && /^--td-[a-z0-9-]+$/i.test(k) && typeof v === 'string' && v.length <= 100 && !/url\(|;|\{/i.test(v)) {
              // 第一次改某个变量时记下原值：插件停用/卸载后要还原，
              // 否则主站会一直停留在「被这个插件换过肤」的状态，只有刷新才恢复
              if (!runtime.themeVars.has(k)) {
                runtime.themeVars.set(k, document.documentElement.style.getPropertyValue(k))
              }
              document.documentElement.style.setProperty(k, v)
            }
          }
          reply(runtime, callId, true)
          break
        }
        case 'registerMessageAction': {
          const desc = (args[0] ?? {}) as { id?: unknown; label?: unknown }
          const id = String(desc.id ?? '').trim()
          const label = String(desc.label ?? '').trim()
          if (!id || !label || label.length > 16) {
            reply(runtime, callId, false, undefined, 'invalid action desc')
            return
          }
          const list = state.actions[runtime.plugin.id] ?? (state.actions[runtime.plugin.id] = [])
          // 数量上限：右键菜单按插件全量渲染，无上限会让一个插件把菜单顶爆
          if (!list.some((a) => a.id === id)) {
            if (list.length >= 10) {
              reply(runtime, callId, false, undefined, 'too many message actions (max 10)')
              return
            }
            list.push({ id, label })
          }
          reply(runtime, callId, true)
          break
        }
        case 'me': {
          const u = useAuthStore().user
          reply(runtime, callId, true, u ? { id: u.id, nickname: u.nickname } : null)
          break
        }
        case 'conv.current': {
          const c = useConversationsStore().currentConv
          reply(runtime, callId, true, c ? convBrief(c) : null)
          break
        }
        case 'conv.list': {
          const rows = await convApi.list()
          reply(runtime, callId, true, (rows ?? []).slice(0, 50).map(convBrief))
          break
        }
        case 'conv.members': {
          const convStore = useConversationsStore()
          const convId = convStore.currentConvId
          if (!convId) {
            reply(runtime, callId, true, [])
            return
          }
          const rows = await convApi.members(convId)
          reply(
            runtime,
            callId,
            true,
            (rows ?? []).map((m) => ({
              userId: m.userId,
              nickname: m.user?.nickname ?? '',
              role: m.role,
            })),
          )
          break
        }
        case 'users.search': {
          const kw = String(args[0] ?? '').slice(0, 50)
          if (!kw) {
            reply(runtime, callId, true, [])
            return
          }
          const rows = await userApi.search(kw)
          // 目录信息只含定位字段：username 可用于 send 定向，绝不带 email
          reply(
            runtime,
            callId,
            true,
            (rows ?? []).map((u) => ({
              id: u.id,
              username: u.username,
              nickname: u.nickname,
              avatarColor: u.avatarColor,
            })),
          )
          break
        }
        case 'removeSidePanel': {
          delete state.panels[runtime.plugin.id]
          reply(runtime, callId, true)
          break
        }
        case 'messages.recent': {
          const want = Math.max(1, Math.min(50, Number(args[0] ?? 20) || 20))
          // 只给「已落库的可见消息」：
          //  - 乐观消息（pending/failed/id<=0）还没确认，不该被插件当历史读走
          //  - 撤回消息只置 isRecalled 不清 content，直接下发等于把撤回原文交给插件
          const msgs = useConversationsStore()
            .currentMessages.filter((m) => m.id > 0 && !m.pending && !m.failed)
            .slice(-want)
          reply(
            runtime,
            callId,
            true,
            msgs.map((m) => ({
              id: m.id,
              senderId: m.senderId,
              msgType: m.msgType,
              content: m.isRecalled ? '' : m.content,
              createdAt: m.createdAt,
              recalled: m.isRecalled,
            })),
          )
          break
        }
        case 'messages.search': {
          const kw = String(args[0] ?? '').trim().slice(0, 50)
          const opts = (args[1] ?? {}) as { convId?: unknown; limit?: unknown }
          const convId = Number(opts.convId)
          const limit = Math.max(1, Math.min(50, Number(opts.limit ?? 20) || 20))
          if (!kw) {
            reply(runtime, callId, true, [])
            return
          }
          const rows = await searchApi.messages(kw, Number.isFinite(convId) && convId > 0 ? convId : undefined, limit)
          reply(
            runtime,
            callId,
            true,
            (rows ?? []).map((h) => ({
              messageId: h.messageId,
              conversationId: h.conversationId,
              convType: h.convType,
              convName: h.convName,
              senderId: h.senderId,
              senderNickname: h.senderNickname,
              msgType: h.msgType,
              content: h.content,
              createdAt: h.createdAt,
            })),
          )
          break
        }
        case 'draft.get': {
          const convStore = useConversationsStore()
          const convId = convStore.currentConvId
          if (!convId) {
            reply(runtime, callId, true, '')
            return
          }
          // pendingDrafts 是去抖写入，先落定再读，避免刚输入的内容读不到
          convStore.flushDraft(convId)
          reply(runtime, callId, true, convStore.draftOf(convId))
          break
        }
        case 'draft.set': {
          const convStore = useConversationsStore()
          const convId = convStore.currentConvId
          const text = String(args[0] ?? '')
          if (!convId) {
            reply(runtime, callId, false, undefined, 'no current conversation')
            return
          }
          if (text.length > 8192) {
            reply(runtime, callId, false, undefined, 'draft too large (max 8192)')
            return
          }
          // 编辑模式下输入区被消息正文占用，插件写草稿会互相覆盖，明确拒绝
          if (convStore.editingMessage) {
            reply(runtime, callId, false, undefined, 'composer is editing a message')
            return
          }
          convStore.setExternalDraft(convId, text)
          reply(runtime, callId, true)
          break
        }
        case 'clipboard.writeText': {
          const text = String(args[0] ?? '')
          if (!text) {
            reply(runtime, callId, true)
            return
          }
          if (text.length > 8192) {
            reply(runtime, callId, false, undefined, 'text too large (max 8192)')
            return
          }
          // 与主界面共用同一套回退，插件在内网 http 部署下也能复制
          if (await copyText(text)) reply(runtime, callId, true)
          else reply(runtime, callId, false, undefined, 'clipboard write failed')
          break
        }
        case 'nav.openConversation': {
          const convId = Number(args[0])
          if (!Number.isFinite(convId) || convId <= 0) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          await useConversationsStore().openConversation(convId)
          reply(runtime, callId, true)
          break
        }
        case 'nav.jumpToMessage': {
          const convStore = useConversationsStore()
          const convId = convStore.currentConvId
          const messageId = Number(args[0])
          if (!convId || !Number.isFinite(messageId) || messageId <= 0) {
            reply(runtime, callId, false, undefined, 'invalid message id')
            return
          }
          const ok = await convStore.openConversationAtMessage(convId, messageId)
          reply(runtime, callId, true, ok)
          break
        }
        case 'toast': {
          const text = String(args[0] ?? '').slice(0, 200)
          if (!text) {
            reply(runtime, callId, true)
            return
          }
          const kind = String(args[1] ?? 'info')
          if (kind === 'success') void notice.success(text)
          else if (kind === 'warning') void notice.warning(text)
          else if (kind === 'error') void notice.error(text)
          else void notice.info(text)
          reply(runtime, callId, true)
          break
        }
        // SDK v3：全站页面注册（同一 id 覆盖；数量上限防止一个插件把路由表顶爆）
        case 'addPage':
        case 'setPage': {
          const page = validatePage(args[0])
          if (!page) {
            reply(runtime, callId, false, undefined, 'invalid page desc')
            return
          }
          const list = state.pages[runtime.plugin.id] ?? (state.pages[runtime.plugin.id] = [])
          const idx = list.findIndex((p) => p.id === page.id)
          if (idx >= 0) list[idx] = page
          else {
            if (list.length >= 20) {
              reply(runtime, callId, false, undefined, 'too many pages (max 20)')
              return
            }
            list.push(page)
          }
          reply(runtime, callId, true)
          break
        }
        case 'removePage': {
          const id = String(args[0] ?? '')
          const list = state.pages[runtime.plugin.id]
          if (list) {
            const idx = list.findIndex((p) => p.id === id)
            if (idx >= 0) list.splice(idx, 1)
            if (!list.length) delete state.pages[runtime.plugin.id]
          }
          reply(runtime, callId, true)
          break
        }
        // SDK v3：服务端用户数据（后端按「用户 + 插件记录 id + key」隔离；
        // 插件沙箱拿不到自己的 id，这里由宿主注入 runtime.plugin.id）
        case 'data.get': {
          const key = String(args[0] ?? '')
          if (!key || key.length > 120) {
            reply(runtime, callId, false, undefined, 'invalid data key')
            return
          }
          const r = await pluginDataApi.get(runtime.plugin.id, key)
          reply(runtime, callId, true, r.value ?? '')
          break
        }
        case 'data.set': {
          const key = String(args[0] ?? '')
          const value = String(args[1] ?? '')
          if (!key || key.length > 120 || value.length > 64 * 1024) {
            reply(runtime, callId, false, undefined, 'invalid data key or value too large')
            return
          }
          await pluginDataApi.set(runtime.plugin.id, key, value)
          reply(runtime, callId, true)
          break
        }
        case 'data.remove': {
          const key = String(args[0] ?? '')
          if (!key || key.length > 120) {
            reply(runtime, callId, false, undefined, 'invalid data key')
            return
          }
          await pluginDataApi.remove(runtime.plugin.id, key)
          reply(runtime, callId, true)
          break
        }
        case 'data.keys': {
          const r = await pluginDataApi.keys(runtime.plugin.id)
          reply(runtime, callId, true, (r.keys ?? []).slice(0, 500))
          break
        }
        case 'ai.status': {
          const r = await aiApi.status()
          reply(runtime, callId, true, { enabled: r.enabled === true, model: String(r.model ?? '') })
          break
        }
        case 'ai.chat': {
          const raw = Array.isArray(args[0]) ? (args[0] as unknown[]) : []
          if (!raw.length || raw.length > 40) {
            reply(runtime, callId, false, undefined, 'messages 数量需为 1-40')
            return
          }
          const messages: AIMessage[] = []
          let total = 0
          for (const item of raw) {
            const m = item as { role?: unknown; content?: unknown }
            const role = String(m?.role ?? '')
            const content = String(m?.content ?? '')
            if (role !== 'system' && role !== 'user' && role !== 'assistant') {
              reply(runtime, callId, false, undefined, '非法消息角色')
              return
            }
            if (content.length > 32 * 1024) {
              reply(runtime, callId, false, undefined, '单条消息超过 32KB')
              return
            }
            total += content.length
            messages.push({ role, content })
          }
          if (total > 96 * 1024) {
            reply(runtime, callId, false, undefined, '上下文超过 96KB')
            return
          }
          const r = await aiApi.chat(messages)
          reply(runtime, callId, true, { content: String(r.content ?? '') })
          break
        }
        case 'nav.openPluginPage': {
          const pluginId = String(args[0] ?? '')
          const pageId = String(args[1] ?? '')
          if (!/^[a-zA-Z0-9_-]{1,40}$/.test(pluginId) || !/^[a-z0-9_-]{1,40}$/.test(pageId)) {
            reply(runtime, callId, false, undefined, 'invalid plugin page id')
            return
          }
          window.location.assign(`${import.meta.env.BASE_URL}plugin/${pluginId}/${pageId}`)
          reply(runtime, callId, true)
          break
        }
        // ===== SDK v5：会话写操作（conv:write） =====
        case 'conv.createSingle': {
          const userId = positiveId(args[0])
          if (!userId) {
            reply(runtime, callId, false, undefined, 'invalid user id')
            return
          }
          const c = await convApi.createSingle(userId)
          reply(runtime, callId, true, convBrief(c))
          break
        }
        case 'conv.createGroup': {
          const name = boundedText(args[0], 60).trim()
          if (!name) {
            reply(runtime, callId, false, undefined, 'invalid group name')
            return
          }
          const c = await convApi.createGroup(name)
          reply(runtime, callId, true, convBrief(c))
          break
        }
        case 'conv.rename': {
          const convId = positiveId(args[0])
          const name = boundedText(args[1], 60).trim()
          if (!convId || !name) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or name')
            return
          }
          await convApi.rename(convId, name)
          reply(runtime, callId, true)
          break
        }
        case 'conv.invite': {
          const convId = positiveId(args[0])
          const userIds = Array.isArray(args[1])
            ? (args[1] as unknown[]).map(positiveId).filter((id) => id > 0).slice(0, 50)
            : []
          if (!convId || !userIds.length) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or user ids')
            return
          }
          const r = await convApi.invite(convId, userIds)
          reply(runtime, callId, true, { added: Number(r.added ?? 0) })
          break
        }
        case 'conv.leave':
        case 'conv.join':
        case 'conv.remove': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          if (apiName === 'conv.leave') await convApi.leave(convId)
          else if (apiName === 'conv.join') await convApi.join(convId)
          else await convApi.remove(convId)
          reply(runtime, callId, true)
          break
        }
        case 'conv.setPrefs': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          // 只放行三个已知布尔项：插件塞进来的其他字段（含原型污染键）一律过滤
          const raw = (args[1] ?? {}) as Record<string, unknown>
          const prefs: { pinned?: boolean; muted?: boolean; archived?: boolean } = {}
          for (const key of ['pinned', 'muted', 'archived'] as const) {
            if (typeof raw[key] === 'boolean') prefs[key] = raw[key]
          }
          const r = await convApi.setPrefs(convId, prefs)
          reply(runtime, callId, true, { pinned: r.pinned, muted: r.muted, archived: r.archived })
          break
        }
        case 'conv.clear': {
          const convId = positiveId(args[0])
          const upToId = args[1] === undefined ? undefined : positiveId(args[1])
          if (!convId || (args[1] !== undefined && !upToId)) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or message id')
            return
          }
          const r = await convApi.clear(convId, upToId)
          reply(runtime, callId, true, { clearedBeforeId: Number(r.clearedBeforeId ?? 0) })
          break
        }
        case 'conv.files': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          const rows = await convApi.files(convId)
          reply(
            runtime,
            callId,
            true,
            (rows ?? []).slice(0, 100).map((f) => ({
              id: f.id,
              name: f.name,
              url: f.url,
              size: f.size,
              uploaderId: f.uploaderId,
              uploaderName: f.uploaderName,
              createdAt: f.createdAt,
            })),
          )
          break
        }
        case 'conv.addFile': {
          const convId = positiveId(args[0])
          const f = (args[1] ?? {}) as Record<string, unknown>
          const name = boundedText(f.name, 60).trim()
          const url = boundedText(f.url, 2000)
          const size = Number(f.size)
          if (
            !convId ||
            !name ||
            !/^https?:\/\//i.test(url) ||
            !Number.isFinite(size) ||
            !Number.isInteger(size) ||
            size < 0
          ) {
            reply(runtime, callId, false, undefined, 'invalid file desc')
            return
          }
          const row = await convApi.addFile(convId, { name, url, size })
          reply(runtime, callId, true, row)
          break
        }
        case 'conv.removeFile': {
          const fileId = positiveId(args[0])
          if (!fileId) {
            reply(runtime, callId, false, undefined, 'invalid file id')
            return
          }
          await convApi.removeFile(fileId)
          reply(runtime, callId, true)
          break
        }
        case 'conv.setAnnouncement': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          await convApi.setAnnouncement(convId, boundedText(args[1], 8000))
          reply(runtime, callId, true)
          break
        }
        case 'conv.kick':
        case 'conv.transfer': {
          const convId = positiveId(args[0])
          const userId = positiveId(args[1])
          if (!convId || !userId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or user id')
            return
          }
          if (apiName === 'conv.kick') await convApi.kick(convId, userId)
          else await convApi.transfer(convId, userId)
          reply(runtime, callId, true)
          break
        }
        case 'conv.setAdmin': {
          const convId = positiveId(args[0])
          const userId = positiveId(args[1])
          if (!convId || !userId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or user id')
            return
          }
          await convApi.setAdmin(convId, userId, args[2] === true)
          reply(runtime, callId, true)
          break
        }
        case 'conv.mute': {
          const convId = positiveId(args[0])
          const userId = positiveId(args[1])
          const minutes = Number(args[2])
          if (!convId || !userId || !Number.isFinite(minutes) || minutes < 0 || minutes > 60 * 24 * 30) {
            reply(runtime, callId, false, undefined, 'invalid mute arguments')
            return
          }
          const r = await convApi.mute(convId, userId, Math.trunc(minutes))
          reply(runtime, callId, true, { mutedUntil: r.mutedUntil ?? null })
          break
        }
        case 'conv.createInviteLink': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          const raw = args[1]
          const expiresDays =
            raw === undefined ? 7 : Math.max(0, Math.min(365, Math.trunc(Number(raw) || 0)))
          const r = await convApi.createInviteLink(convId, expiresDays)
          reply(runtime, callId, true, { token: r.token, path: r.path, expiresAt: r.expiresAt ?? null })
          break
        }
        // ===== SDK v5：消息历史（conv:read）与写操作（message:send） =====
        case 'message.history': {
          const convId = positiveId(args[0])
          if (!convId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id')
            return
          }
          const opts = (args[1] ?? {}) as Record<string, unknown>
          const limit = Math.max(1, Math.min(50, Math.trunc(Number(opts.limit ?? 30) || 30)))
          const beforeId = opts.beforeId === undefined ? undefined : positiveId(opts.beforeId)
          const afterId = opts.afterId === undefined ? undefined : positiveId(opts.afterId)
          if ((opts.beforeId !== undefined && !beforeId) || (opts.afterId !== undefined && !afterId)) {
            reply(runtime, callId, false, undefined, 'invalid cursor id')
            return
          }
          const page = afterId
            ? await convApi.messagesAfter(convId, afterId, limit)
            : await convApi.messages(convId, beforeId, limit)
          reply(runtime, callId, true, {
            hasMore: page.hasMore === true,
            messages: (page.messages ?? []).map((m) => ({
              id: m.id,
              senderId: m.senderId,
              msgType: m.msgType,
              // 撤回消息正文不下发，与 messages.recent 同一口径
              content: m.isRecalled ? '' : m.content,
              createdAt: m.createdAt,
              recalled: m.isRecalled,
            })),
          })
          break
        }
        case 'message.delete': {
          const convId = positiveId(args[0])
          const messageId = positiveId(args[1])
          if (!convId || !messageId) {
            reply(runtime, callId, false, undefined, 'invalid conversation id or message id')
            return
          }
          await convApi.deleteMessage(convId, messageId)
          useConversationsStore().removeMessageLocal(convId, messageId)
          reply(runtime, callId, true)
          break
        }
        case 'message.recall': {
          const messageId = positiveId(args[0])
          if (!messageId) {
            reply(runtime, callId, false, undefined, 'invalid message id')
            return
          }
          // 与用户手动撤回一致：只发 WS 帧，等服务端广播再更新本地
          useConversationsStore().recallMessage(messageId)
          reply(runtime, callId, true)
          break
        }
        case 'message.edit': {
          const messageId = positiveId(args[0])
          const content = boundedText(args[1], 8000)
          if (!messageId || !content.trim()) {
            reply(runtime, callId, false, undefined, 'invalid message id or content')
            break
          }
          // editMessage 是异步函数：必须 await 后再回传 boolean，否则 postMessage
          // 会尝试克隆 Promise 直接抛 DataCloneError，插件侧永远收到失败。
          const ok = await useConversationsStore().editMessage(messageId, content)
          reply(runtime, callId, true, ok)
          break
        }
        case 'message.react': {
          const messageId = positiveId(args[0])
          const emoji = boundedText(args[1], 16)
          if (!messageId || !emoji) {
            reply(runtime, callId, false, undefined, 'invalid message id or emoji')
            return
          }
          const ok = useConversationsStore().toggleReaction(messageId, emoji, args[2] === true)
          reply(runtime, callId, true, ok)
          break
        }
        case 'message.favorite': {
          const messageId = positiveId(args[0])
          if (!messageId) {
            reply(runtime, callId, false, undefined, 'invalid message id')
            return
          }
          // favorites store 内部调 favoriteApi 并同步 ids/items，收藏夹无需刷新即一致
          const favorites = useFavoritesStore()
          if (args[1] === false) await favorites.remove(messageId)
          else await favorites.add(messageId)
          reply(runtime, callId, true)
          break
        }
        case 'message.report': {
          const messageId = positiveId(args[0])
          if (!messageId) {
            reply(runtime, callId, false, undefined, 'invalid message id')
            return
          }
          const r = await moderationApi.report(messageId, boundedText(args[1], 200))
          reply(runtime, callId, true, { ok: true, duplicate: r.duplicate === true })
          break
        }
        // ===== SDK v5：账号关系（ui:host）与宿主文件上传（file:upload） =====
        case 'users.blockStatus': {
          const userId = positiveId(args[0])
          if (!userId) {
            reply(runtime, callId, false, undefined, 'invalid user id')
            return
          }
          const r = await userApi.blockStatus(userId)
          reply(runtime, callId, true, { blocked: r.blocked === true })
          break
        }
        case 'users.block':
        case 'users.unblock': {
          const userId = positiveId(args[0])
          if (!userId) {
            reply(runtime, callId, false, undefined, 'invalid user id')
            return
          }
          if (apiName === 'users.block') await userApi.block(userId)
          else await userApi.unblock(userId)
          reply(runtime, callId, true)
          break
        }
        case 'file.upload': {
          const kind = String(args[0] ?? '')
          if (!UPLOAD_KINDS.includes(kind as (typeof UPLOAD_KINDS)[number])) {
            reply(runtime, callId, false, undefined, 'invalid upload kind')
            return
          }
          const dataUrl = String(args[1] ?? '')
          // 只接受 data:<mime>;base64,<payload>；先在字符串层卡长度再进 atob
          const match = /^data:([a-z0-9.+-]+\/[a-z0-9.+-]+);base64,([A-Za-z0-9+/=]+)$/i.exec(dataUrl)
          if (!match || dataUrl.length > 1.5 * 1024 * 1024) {
            reply(runtime, callId, false, undefined, 'invalid data url')
            return
          }
          // 显式绑定 ArrayBuffer：TS 6 下裸 Uint8Array 默认是 ArrayBufferLike，不能直接当 BlobPart
          let bytes: Uint8Array<ArrayBuffer>
          try {
            const binary = atob(match[2]!)
            bytes = new Uint8Array(new ArrayBuffer(binary.length))
            for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
          } catch {
            reply(runtime, callId, false, undefined, 'invalid base64 data')
            return
          }
          if (bytes.byteLength > 1024 * 1024) {
            reply(runtime, callId, false, undefined, 'file too large (max 1MB)')
            return
          }
          const filename = boundedText(args[2], 120) || 'file'
          const r = await mediaApi.upload(
            kind as (typeof UPLOAD_KINDS)[number],
            new Blob([bytes], { type: match[1]! }),
            filename,
          )
          reply(runtime, callId, true, {
            url: String(r.url ?? ''),
            size: Number(r.size ?? bytes.byteLength),
            kind: String(r.kind ?? kind),
          })
          break
        }
        default:
          reply(runtime, callId, false, undefined, `unknown api: ${apiName}`)
      }
    } catch (e) {
      reply(runtime, callId, false, undefined, String((e as Error)?.message ?? e))
    } finally {
      runtime.inFlight -= 1
    }
  }

  // ----- 事件分发 -----

  function dispatchEvent(event: string, payload: unknown) {
    const required = EVENT_PERMISSION[event]
    for (const rt of runtimes.values()) {
      if (required && !rt.plugin.permissions.includes(required)) continue
      postToSandbox(rt, { __mc: 'event', event, payload })
    }
  }

  function handleBroadcastFrame(frame: ServerFrame) {
    if (frame.type === 'message') dispatchEvent('message:new', frame)
    else if (frame.type === 'recall') dispatchEvent('message:recall', frame)
    else if (frame.type === 'presence') dispatchEvent('presence', frame)
  }

  /** 自定义消息类型渲染：向注册了该类型的插件请求 UI 描述 */
  function requestRender(msgType: string, payload: unknown): Promise<PanelDesc | null> {
    for (const rt of runtimes.values()) {
      if (!rt.rendererTypes.has(msgType)) continue
      return new Promise((resolve) => {
        const callId = ++rt.renderSeq
        const timer = setTimeout(() => {
          rt.pendingRenders.delete(callId)
          resolve(null)
        }, 1500)
        rt.pendingRenders.set(callId, {
          resolve: (d) => {
            clearTimeout(timer)
            resolve(d)
          },
          reject: () => {
            clearTimeout(timer)
            resolve(null)
          },
        })
        postToSandbox(rt, { __mc: 'render', callId, msgType, payload })
      })
    }
    return Promise.resolve(null)
  }

  function hasRenderer(msgType: string): boolean {
    for (const rt of runtimes.values()) if (rt.rendererTypes.has(msgType)) return true
    return false
  }

  // ----- 生命周期 -----

  function mountRuntime(plugin: Plugin, code: string) {
    if (runtimes.has(plugin.id)) return
    const iframe = document.createElement('iframe')
    iframe.setAttribute('sandbox', 'allow-scripts')
    // 媒体自动播放委托：插件播放器的「播放」按钮在宿主的声明式面板里点击，
    // 音频却由沙箱文档里的 <audio> 发出——跨文档没有这个委托，浏览器会把
    // 未发生过用户手势的沙箱帧当作自动播放拦下（表现：点了播放没声音）。
    iframe.setAttribute('allow', 'autoplay')
    // 隐私加固：第三方媒体 / 请求不应从 Referer 学到站点 URL（opaque origin
    // 下多数浏览器本就不发，这里显式声明兜底差异实现）
    iframe.setAttribute('referrerpolicy', 'no-referrer')
    iframe.style.display = 'none'
    // 监听器必须存进 Runtime：卸载时要按同一个引用 removeEventListener
    // 这里必须先声明后赋值：onMessage 回调内部要引用 runtime（互相引用），无法合并为 const
    // eslint-disable-next-line prefer-const
    let runtime: Runtime
    const onMessage = (ev: MessageEvent) => handleSandboxMessage(runtime, ev)
    runtime = {
      plugin,
      iframe,
      token: uuid(),
      // 初始文档由宿主亲手注入，默认可信；此后每次 load 都要重新确认（见 handleFrameLoad）
      verified: true,
      verifyTimer: null,
      rendererTypes: new Set(),
      inFlight: 0,
      renderSeq: 0,
      pendingRenders: new Map(),
      onMessage,
      themeVars: new Map(),
    }
    // sandbox 标志拦不住插件 location.href 自导航（无 allow-top-navigation 时对自身导航
    // 本就不需要任何标志），导航后的新文档自带 CSP，buildSandboxCsp 形同虚设，却共用
    // 同一个 WindowProxy。防线：
    //  1) 沙箱每条出站消息必须带回引导期 token（新文档拿不到）→ call/renderResult 被拒收；
    //  2) 每次 iframe load 都视为「文档可能已换人」：暂停宿主→沙箱投递并向沙箱要 pong，
    //     1.5s 内拿不到合法 pong 就整个卸载该 runtime（面板/右键动作一并清掉）。
    iframe.addEventListener('load', () => handleFrameLoad(runtime))
    // 用 srcdoc 注入：sandbox 未给 allow-same-origin 时，父页面无权访问
    // iframe.contentWindow.document，document.open/write 会直接抛 SecurityError，
    // 插件永远不会启动；srcdoc 在挂载前写入即可正常执行且仍是 opaque origin
    iframe.srcdoc = bootHtml(code, plugin.allowedHosts ?? [], runtime.token, window.location.origin)
    window.addEventListener('message', onMessage)
    document.body.appendChild(iframe)
    runtimes.set(plugin.id, runtime)
  }

  /** iframe 每次 load（含初始 srcdoc）都要重新确认当前文档身份 */
  function handleFrameLoad(runtime: Runtime) {
    runtime.verified = false
    if (runtime.verifyTimer) clearTimeout(runtime.verifyTimer)
    runtime.verifyTimer = setTimeout(() => {
      console.warn(`[plugin:${runtime.plugin.name}] 沙箱文档未通过身份校验（可能发生自导航），已卸载`)
      unmountRuntime(runtime.plugin.id)
    }, 1500)
    // ping 故意不走 postToSandbox：正是要穿过「未验证不投递」的闸门唤醒沙箱回 pong
    runtime.iframe.contentWindow?.postMessage({ __mc: 'ping' }, '*')
  }

  /** 卸载单个运行时：解绑 window message 监听器，再移除 iframe */
  function unmountRuntime(pluginId: number) {
    const rt = runtimes.get(pluginId)
    if (!rt) return
    if (rt.verifyTimer) {
      clearTimeout(rt.verifyTimer)
      rt.verifyTimer = null
    }
    window.removeEventListener('message', rt.onMessage)
    for (const p of rt.pendingRenders.values()) p.reject(new Error('runtime unmounted'))
    rt.pendingRenders.clear()
    rt.iframe.remove()
    // 还原这个插件改过的主题变量（原值为空串表示原本没设置过，直接移除）
    for (const [key, original] of rt.themeVars) {
      if (original) document.documentElement.style.setProperty(key, original)
      else document.documentElement.style.removeProperty(key)
    }
    rt.themeVars.clear()
    runtimes.delete(pluginId)
    delete state.panels[pluginId]
    delete state.pages[pluginId]
    delete state.actions[pluginId]
  }

  async function start(skipReload = false) {
    if (state.started) return
    const seq = ++startSeq
    const pluginsStore = usePluginsStore()
    // 调用方（聊天引导）可能已拉过 active 清单并据此决定是否加载宿主，
    // 此时跳过重复请求；手动启动 / 插件页启动仍按原样刷新清单。
    if (!skipReload) await pluginsStore.loadActive()
    if (seq !== startSeq) return
    // 先订阅广播帧：单个插件代码拉取失败时，其余插件仍要能收到 message/recall/presence
    const ws = useWsStore()
    offFrame = ws.onFrame(handleBroadcastFrame)
    state.started = true

    // 并发拉取：串行 await 会让第 N 个插件等前 N-1 个全部返回
    //（5 个插件 × 200ms 延迟 ≈ 1 秒才挂上最后一个）。挂载仍按顺序做，避免 DOM 顺序抖动。
    const failed: string[] = []
    const active = pluginsStore.plugins.filter((p) => !p.globalDisabled)
    const loaded = await Promise.all(
      active.map(async (p) => {
        try {
          const code = await fetchPluginCode(p.id)
          // 非 200（被全局下架 / 已 purge / 网络抖动）会拿到空串：不要挂一个空 iframe
          if (!code) throw new Error('empty plugin code')
          return { p, code }
        } catch (e) {
          // 一个插件坏掉不能连累其他插件
          failed.push(p.name)
          console.warn(`[plugin:${p.name}] load failed:`, e)
          return null
        }
      }),
    )
    // 拉取插件代码期间宿主可能已被 stop()：不能再挂 iframe/监听器。
    if (!state.started || seq !== startSeq) return
    for (const row of loaded) {
      if (!row) continue
      mountRuntime(row.p, row.code)
    }
    if (failed.length) {
      void notice.warning(
        failed.length === 1
          ? `插件「${failed[0]}」加载失败，可在插件管理中重新启用`
          : `${failed.length} 个插件加载失败：${failed.join('、')}`,
      )
    }
  }

  async function fetchPluginCode(pluginId: number): Promise<string> {
    return pluginApi.code(pluginId)
  }

  function stop() {
    startSeq += 1
    offFrame?.()
    offFrame = null
    // unmountRuntime 会删除当前项，Map 迭代器按序遍历时这是安全的
    for (const id of runtimes.keys()) unmountRuntime(id)
    state.panels = {}
    state.pages = {}
    state.started = false
  }

  /** 用户启停插件后调用：卸载对应运行时或挂载新运行时 */
  async function reloadPlugin(plugin: Plugin) {
    if (plugin.globalDisabled || !plugin.enabled) {
      unmountRuntime(plugin.id)
      return
    }
    // 先取代码再卸载：拉取失败时保留旧运行时，
    // 否则「服务端已启用、本地面板和菜单项却消失」，只能整页刷新才恢复
    let code = ''
    try {
      code = await fetchPluginCode(plugin.id)
    } catch (e) {
      console.warn(`[plugin:${plugin.name}] reload failed:`, e)
    }
    if (!code) {
      void notice.error(`插件「${plugin.name}」加载失败，请稍后重试`)
      return
    }
    unmountRuntime(plugin.id)
    mountRuntime(plugin, code)
  }

  /** 侧边栏 UI 动作回传（§8.2 button/input 的 action） */
  function panelAction(pluginId: number, action: string, value?: unknown) {
    const rt = runtimes.get(pluginId)
    if (!rt) return
    postToSandbox(rt, { __mc: 'event', event: 'ui:action', payload: { action, value } })
  }

  /**
   * 插件页面内 UI 动作回传（SDK v3）：payload 带 scope:'page' + pageId，
   * 插件可据此区分侧栏面板动作与页面动作，旧面板 payload 形状保持不变。
   */
  function pageAction(pluginId: number, pageId: string, action: string, value?: unknown) {
    const rt = runtimes.get(pluginId)
    if (!rt) return
    postToSandbox(rt, { __mc: 'event', event: 'ui:action', payload: { scope: 'page', pageId, action, value } })
  }

  /** 所有插件注册的右键菜单动作（供消息菜单渲染） */
  function pluginActions(): PluginMessageAction[] {
    const out: PluginMessageAction[] = []
    for (const [key, list] of Object.entries(state.actions)) {
      const pluginId = Number(key)
      const rt = runtimes.get(pluginId)
      if (!rt) continue
      for (const a of list) out.push({ pluginId, pluginName: rt.plugin.name, id: a.id, label: a.label })
    }
    return out
  }

  /**
   * 触发某个插件的消息动作：只投递给该插件的运行时，不广播给其他插件。
   * 只声明 ui:actions 的插件不能拿到整条消息（含正文），只能拿到定位信息；
   * 需要正文必须同时声明 message:read。
   */
  function runMessageAction(pluginId: number, actionId: string, message: unknown) {
    const rt = runtimes.get(pluginId)
    if (!rt || !rt.plugin.permissions.includes('ui:actions')) return
    const payload = rt.plugin.permissions.includes('message:read')
      ? { actionId, message }
      : { actionId, message: messageMeta(message) }
    postToSandbox(rt, { __mc: 'event', event: 'message:action', payload })
  }

  return {
    state: readonly(state),
    start,
    stop,
    reloadPlugin,
    requestRender,
    hasRenderer,
    panelAction,
    pageAction,
    pluginActions,
    runMessageAction,
    notifyConvOpen: (convId: number) => dispatchEvent('conv:open', { convId }),
  }
}

export type PluginHost = ReturnType<typeof createHost>

let host: PluginHost | null = null

/** 全局单例：主应用生命周期内只有一个插件宿主 */
export function usePluginHost(): PluginHost {
  if (!host) host = createHost()
  return host
}

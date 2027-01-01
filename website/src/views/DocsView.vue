<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import DOMPurify from 'dompurify'

import UiIcon from '@/components/UiIcon.vue'
import { currentLang } from '@/i18n'
import { BRANCH, REPO } from '@/links'

// 文档页样式随路由分包加载
import '@/styles/docs.css'

/**
 * marked 动态导入：文档解析器只进入 /docs 分包，不阻塞首页。
 * 模块级 Promise 缓存，切换文档不重复 import。
 */
let markedPromise: Promise<typeof import('marked')['marked']> | null = null
function loadMarked() {
  if (!markedPromise) markedPromise = import('marked').then((m) => m.marked)
  return markedPromise
}

/** 让出主线程：大文档解析放到空闲时段，避免切换文档时卡住输入 */
function whenIdle(): Promise<void> {
  return new Promise((resolve) => {
    if (typeof window.requestIdleCallback === 'function') {
      window.requestIdleCallback(() => resolve(), { timeout: 200 })
    } else {
      setTimeout(resolve, 0)
    }
  })
}

type Lang = 'zh' | 'en'

interface DocItem {
  group?: boolean
  file?: string
  zh: string
  en: string
  descZh?: string
  descEn?: string
}

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

/** 文档目录：与 docs/ 下的源文件对应（由 scripts/sync-docs 同步到 public/docs） */
const DOCS: DocItem[] = [
  { group: true, zh: '入门', en: 'Getting started' },
  {
    file: 'getting-started.md',
    zh: '项目总览',
    en: 'Project overview',
    descZh: '定位、快速开始、插件开发与升级部署',
    descEn: 'Positioning, quick start, plugin dev, upgrades',
  },
  {
    file: 'changelog.md',
    zh: '更新日志',
    en: 'Changelog',
    descZh: '各版本新增、修复与性能变更记录',
    descEn: 'Features, fixes and perf changes per release',
  },
  {
    file: 'client-guide.md',
    zh: '客户端接入指南',
    en: 'Client integration guide',
    descZh: '桌面 / 移动 / SSO / Hub 接入主站的来源登记、登录、WS 与会话管理',
    descEn: 'Origin setup, auth, WS and sessions for desktop / mobile / SSO / Hub',
  },
  {
    file: 'ecosystem.md',
    zh: '项目组架构与集成',
    en: 'Ecosystem & integration',
    descZh: '核心与组件关系、登录拓扑、契约金样本、部署组合与发版协同',
    descEn: 'Core/components, login topology, contracts, deploys & releases',
  },
  {
    file: 'git-workflow.md',
    zh: 'Git 开发与提交规范',
    en: 'Git workflow & commits',
    descZh: '分支、提交信息、文档同提交、自检清单与协同发版约定',
    descEn: 'Branches, commit messages, docs-with-code, checks and releases',
  },
  { group: true, zh: '设计与架构', en: 'Design & architecture' },
  {
    file: 'design.md',
    zh: '设计文档',
    en: 'Design doc',
    descZh: '产品定位、架构、数据库、WS 协议、插件系统',
    descEn: 'Product, architecture, DB, WS protocol, plugins',
  },
  {
    file: 'adr-0001-deployment.md',
    zh: 'ADR-0001 部署拓扑与消息投递',
    en: 'ADR-0001 Deployment topology',
    descZh: '明确单实例拓扑、消息投递语义与重新评估条件',
    descEn: 'Single-instance topology, delivery semantics and reconsideration triggers',
  },
  {
    file: 'api-spec.md',
    zh: '后端需求规格',
    en: 'Backend API spec',
    descZh: '接口契约、校验规则、错误码、验收标准',
    descEn: 'Contracts, validation, error codes, acceptance',
  },
  {
    file: 'api-reference.md',
    zh: 'API 文档',
    en: 'API reference',
    descZh: 'REST + WebSocket 全量端点、参数、响应与错误码速查',
    descEn: 'Full REST + WebSocket endpoints, params, responses & errors',
  },
  {
    file: 'restful.md',
    zh: 'RESTful 规范',
    en: 'RESTful conventions',
    descZh: '资源命名、方法、状态码、废弃策略与旧端点迁移表',
    descEn: 'Resource naming, methods, status codes, deprecation & migration',
  },
  {
    file: 'frontend-guide.md',
    zh: '前端技术方案',
    en: 'Frontend guide',
    descZh: '结构、状态管理、WS 链路、性能约定与踩坑',
    descEn: 'Structure, state, WS, performance notes & pitfalls',
  },
  {
    file: 'ui-design.md',
    zh: 'UI 设计方案',
    en: 'UI design',
    descZh: '设计令牌、动效规范、组件手感与验收标准',
    descEn: 'Design tokens, motion, component feel and acceptance criteria',
  },
  {
    file: 'code-review-skills.md',
    zh: '代码审查技能',
    en: 'Code review skills',
    descZh: 'PR-Agent 审查清单：安全审计、正确性、契约、测试与输出要求',
    descEn: 'PR-Agent review checklist: security, correctness, contracts, tests and output',
  },
  {
    file: 'plugin-guide.md',
    zh: '插件开发',
    en: 'Plugin development',
    descZh: '用户插件 / 服务端 WASM 插件的 manifest、权限、沙箱与宿主 API',
    descEn: 'Manifests, permissions, sandbox and host APIs for user and WASM plugins',
  },
  { group: true, zh: '运维与子项目', en: 'Ops & subprojects' },
  {
    file: 'ops-guide.md',
    zh: '运维手册',
    en: 'Ops manual',
    descZh: '环境变量全表、部署、备份升级、排障 FAQ',
    descEn: 'Env vars, deploy, backup & upgrade, troubleshooting',
  },
  {
    file: 'call-servers.md',
    zh: '语音 / 视频通话服务器配置',
    en: 'Voice / video call servers',
    descZh: 'TURN 与 SFU 服务器部署、需要放行的端口与排障',
    descEn: 'Deploying TURN and SFU servers, ports to open and troubleshooting',
  },
  {
    file: 'prerelease.md',
    zh: '预发行版',
    en: 'Pre-releases',
    descZh: '自动预发布：触发路径、版本号与编号分配、安装更新与排障',
    descEn: 'Automatic pre-releases: triggers, numbering, install/update and troubleshooting',
  },
  {
    file: 'email-templates.md',
    zh: '邮件模板',
    en: 'Email templates',
    descZh: '7 个 HTML 邮件模板的变量、域名与 SES 控制台使用说明',
    descEn: '7 HTML email templates, variables, domains and SES console usage',
  },
  {
    file: 'security-migration-guide.md',
    zh: '安全与迁移指南',
    en: 'Security & migration guide',
    descZh: '附件鉴权、认证与登出、实时通道、插件安全、迁移与部署',
    descEn: 'Attachment auth, sessions, realtime, plugin security, migrations',
  },
  {
    file: 'legacy-migration.md',
    zh: '旧站迁移方案（历史）',
    en: 'Legacy migration (historical)',
    descZh: '旧站字段契约历史记录；仓库版本化迁移以 server/migrations/ 为准',
    descEn: 'Historical field contract; repository migrations follow server/migrations/',
  },
  {
    file: 'email-templates-readme.md',
    zh: '邮件模板目录说明',
    en: 'Email templates README',
    descZh: 'SMTP 本地 HTML 模板维护说明（API/SES 通道不读该目录）',
    descEn: 'Local SMTP HTML templates (not used by API/SES transports)',
  },
  {
    file: 'storage-providers.md',
    zh: '对象存储接入',
    en: 'Object storage providers',
    descZh: '服务商预设、端点/区域/寻址风格、连接自检与已知边界',
    descEn: 'Provider presets, endpoint/region/addressing, connection test & limits',
  },
  {
    file: 'server-readme.md',
    zh: '后端运行手册',
    en: 'Server runbook',
    descZh: '配置、迁移、测试、目录结构与覆盖率',
    descEn: 'Config, migrations, tests, structure & coverage',
  },
  {
    file: 'web-readme.md',
    zh: '前端结构速览',
    en: 'Web structure',
    descZh: '目录、命令、聊天界面与设计约定',
    descEn: 'Layout, commands, chat UI & design conventions',
  },
  {
    file: 'website-readme.md',
    zh: '官网运行手册',
    en: 'Website runbook',
    descZh: '官网结构、命令、文档同步与插件市场维护',
    descEn: 'Website structure, commands, docs sync and plugin market upkeep',
  },
  {
    file: 'legal-readme.md',
    zh: '协议维护说明',
    en: 'Legal docs maintenance',
    descZh: '用户协议 / 隐私协议的合规提示与运营主体替换',
    descEn: 'Compliance notes and operator details for Terms / Privacy',
  },
]

const items = DOCS.filter((d) => !!d.file)

/**
 * 侧栏筛选：24 篇文档在窄屏是一条横向长龙，滚动找文档比读文档还慢。
 * 按标题 / 描述 / 文件名匹配，过滤后为空的分组连标题一起隐藏。
 */
const query = ref('')
const groups = computed(() => {
  const q = query.value.trim().toLowerCase()
  const out: { title: DocItem; items: DocItem[] }[] = []
  for (const item of DOCS) {
    if (item.group) {
      out.push({ title: item, items: [] })
      continue
    }
    // 首项之前没有分组标题时给一个空标题占位（模板按 title.zh 判空隐藏）
    if (!out.length) out.push({ title: { group: true, zh: '', en: '' }, items: [] })
    const target = out[out.length - 1]
    if (!q) {
      target.items.push(item)
      continue
    }
    const hay = [item.zh, item.en, item.descZh ?? '', item.descEn ?? '', item.file ?? ''].join(' ').toLowerCase()
    if (hay.includes(q)) target.items.push(item)
  }
  return out.filter((g) => g.items.length > 0)
})
const matchCount = computed(() => groups.value.reduce((n, g) => n + g.items.length, 0))

/** 本页目录（由正文 h2/h3 生成）与当前所在小节 */
interface TocItem {
  id: string
  text: string
  level: number
}
const toc = ref<TocItem[]>([])
const activeHeading = ref('')
const activeHeadingText = computed(() => toc.value.find((h) => h.id === activeHeading.value)?.text ?? '')
const lang = computed<Lang>(() => currentLang())

function label(item: DocItem) {
  return lang.value === 'zh' ? item.zh : item.en
}
function descOf(item: DocItem) {
  return lang.value === 'zh' ? (item.descZh ?? '') : (item.descEn ?? '')
}

const activeFile = computed(() => {
  const f = route.params.file as string | undefined
  return f && items.some((d) => d.file === f) ? f : items[0].file!
})

const activeIndex = computed(() => items.findIndex((d) => d.file === activeFile.value))
const prevItem = computed(() => (activeIndex.value > 0 ? items[activeIndex.value - 1] : null))
const nextItem = computed(() =>
  activeIndex.value >= 0 && activeIndex.value < items.length - 1 ? items[activeIndex.value + 1] : null,
)

const html = ref('')
const loading = ref(true)
const failed = ref(false)

/**
 * 仓库内相对链接 → 站内文档路由。
 * key 用「仓库根相对路径」而非 basename：server/README.md 与 web/README.md
 * 同名，按 basename 映射会把两者都跳到 getting-started.md。
 */
const LINK_MAP: Record<string, string> = {
  'README.md': 'getting-started.md',
  'CHANGELOG.md': 'changelog.md',
  'docs/ops/客户端接入指南.md': 'client-guide.md',
  'docs/architecture/项目组架构与集成.md': 'ecosystem.md',
  'docs/collaboration/Git开发与提交规范.md': 'git-workflow.md',
  'docs/collaboration/代码审查技能.md': 'code-review-skills.md',
  'docs/backend/邮件模板.md': 'email-templates.md',
  'docs/backend/email-templates/README.md': 'email-templates-readme.md',
  'docs/architecture/旧站迁移方案.md': 'legacy-migration.md',
  'docs/architecture/设计文档.md': 'design.md',
  'docs/architecture/adr/0001-部署拓扑与消息投递.md': 'adr-0001-deployment.md',
  'docs/backend/后端需求规格.md': 'api-spec.md',
  'docs/backend/API文档.md': 'api-reference.md',
  'docs/backend/RESTful规范.md': 'restful.md',
  'docs/frontend/前端技术方案.md': 'frontend-guide.md',
  'docs/ops/运维手册.md': 'ops-guide.md',
  'docs/ops/语音视频通话服务器配置.md': 'call-servers.md',
  'docs/ops/预发行版.md': 'prerelease.md',
  'docs/backend/安全与迁移指南.md': 'security-migration-guide.md',
  'docs/backend/storage-providers.md': 'storage-providers.md',
  'docs/frontend/UI设计方案.md': 'ui-design.md',
  'docs/plugins/插件开发.md': 'plugin-guide.md',
  'docs/legal/README.md': 'legal-readme.md',
  'server/README.md': 'server-readme.md',
  'web/README.md': 'web-readme.md',
  'website/README.md': 'website-readme.md',
}

/** marked 会把中文路径百分号编码（docs/backend/%E5%90%8E...md），查表前必须先解码。 */
function decodeDocPath(raw: string): string {
  try {
    return decodeURIComponent(raw)
  } catch {
    return raw
  }
}

/** 把仓库内 md 链接解析为站内文档文件名；未知链接返回 null（不静默跳错页）。 */
function resolveDocLink(href: string): string | null {
  // href 形如 docs/architecture/设计文档.md、server/README.md、../web/README.md 或裸 filename.md
  // 先剥掉 ./、../、/ 前缀再解码：marked 会把中文编码，二者都不处理就查不到表。
  const clean = decodeDocPath(href.replace(/^(?:\.{1,2}\/|\/)+/, '').split('#')[0])
  if (LINK_MAP[clean]) return LINK_MAP[clean]
  // 兼容只写文件名的旧链接：在映射表里按后缀再找一次，仅当唯一时才安全
  // （README.md 这类重名会有多个候选，按 null 处理，不静默跳错页）
  const base = clean.split('/').pop() ?? clean
  const candidates = Object.entries(LINK_MAP).filter(([key]) => key.endsWith('/' + base))
  return candidates.length === 1 ? candidates[0][1] : null
}

/** 标题文本 → 锚点 id：保留中英文与数字，其余字符折成连字符 */
function slugify(text: string): string {
  return text
    .trim()
    .toLowerCase()
    .replace(/[\s\u3000]+/g, '-')
    .replace(/[^\p{L}\p{N}_-]+/gu, '-')
    .replace(/-{2,}/g, '-')
    .replace(/^[-_]+|[-_]+$/g, '')
}

/**
 * 结构增强（在净化之后做，只操作已净化的 DOM）：
 * 1. h2 / h3 补稳定 id + 悬浮锚点，便于把链接分享到具体小节；
 * 2. 顺手产出右侧「本页目录」——长文档（运维手册、接口规格）没有目录只能靠 Ctrl+F；
 * 3. 代码块加复制按钮：文档里有大量命令与 JSON，手动框选很容易多选或漏选。
 */
function enhance(safeHtml: string): { html: string; toc: TocItem[] } {
  // DOMParser 只解析不执行（脚本已被 DOMPurify 去掉），不会触发副作用
  const parsed = new DOMParser().parseFromString(safeHtml, 'text/html')
  const root = parsed.body
  const headings: TocItem[] = []
  const used = new Map<string, number>()

  for (const heading of Array.from(root.querySelectorAll<HTMLElement>('h2, h3'))) {
    const text = (heading.textContent ?? '').replace(/\s+/g, ' ').trim()
    if (!text) continue
    const base = slugify(text) || 'section'
    const seen = used.get(base) ?? 0
    used.set(base, seen + 1)
    const id = seen === 0 ? base : `${base}-${seen}`
    heading.id = id

    const anchor = parsed.createElement('a')
    anchor.className = 'md-anchor'
    anchor.href = `#${id}`
    anchor.setAttribute('aria-label', t('docs.anchor', { title: text }))
    anchor.textContent = '#'
    heading.prepend(anchor)

    headings.push({ id, text, level: heading.tagName === 'H3' ? 3 : 2 })
  }

  for (const pre of Array.from(root.querySelectorAll('pre'))) {
    if (!pre.querySelector('code')) continue
    const wrap = parsed.createElement('div')
    wrap.className = 'md-code'
    pre.replaceWith(wrap)
    wrap.appendChild(pre)
    const button = parsed.createElement('button')
    button.type = 'button'
    button.className = 'md-code__copy'
    button.dataset.state = 'idle'
    button.textContent = t('docs.copyCode')
    wrap.appendChild(button)
  }

  return { html: root.innerHTML, toc: headings }
}

/** 本页目录点击：滚动 + 同步地址栏（可分享），不触发路由跳转，避免整页重载 */
function goToSection(id: string) {
  if (!id) return
  const el = document.getElementById(id)
  if (!el) return
  el.scrollIntoView({ block: 'start' })
  activeHeading.value = id
  history.replaceState(history.state, '', `${location.pathname}${location.search}#${encodeURIComponent(id)}`)
}

let headingObserver: IntersectionObserver | null = null

/** 滚动时高亮当前小节：触发带取视口顶部 32%，标题一进带就算「当前」 */
function observeHeadings() {
  headingObserver?.disconnect()
  headingObserver = null
  if (!toc.value.length || typeof IntersectionObserver === 'undefined') return

  const inBand = new Map<string, boolean>()
  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) inBand.set((entry.target as HTMLElement).id, entry.isIntersecting)
      // 取文档顺序里第一个进入触发带的标题；都不在带内时保留当前项，
      // 否则滚到最后一节（很长）高亮会整段消失
      const current = toc.value.find((h) => inBand.get(h.id))
      if (current) activeHeading.value = current.id
    },
    { rootMargin: '-80px 0px -68% 0px', threshold: 0 },
  )
  for (const h of toc.value) {
    const el = document.getElementById(h.id)
    if (el) observer.observe(el)
  }
  headingObserver = observer
}

onBeforeUnmount(() => headingObserver?.disconnect())

type CopyState = 'idle' | 'done' | 'error'
const copyState = ref<CopyState>('idle')
const copyHint = computed(() =>
  copyState.value === 'done' ? t('docs.copied') : copyState.value === 'error' ? t('docs.copyFailed') : '',
)

async function copyCode(button: HTMLElement) {
  const text = button.parentElement?.querySelector('pre')?.textContent ?? ''
  if (!text) return
  const label: Record<CopyState, string> = {
    idle: t('docs.copyCode'),
    done: t('docs.copied'),
    error: t('docs.copyFailed'),
  }
  try {
    await navigator.clipboard.writeText(text)
    copyState.value = 'done'
  } catch {
    // 非安全上下文 / 无权限：给出明确反馈，用户可手动选中
    copyState.value = 'error'
  }
  button.dataset.state = copyState.value
  button.textContent = label[copyState.value]
  window.setTimeout(() => {
    copyState.value = 'idle'
    // 期间可能已切换文档，旧节点被 v-html 换掉，回写前判一次
    if (!button.isConnected) return
    button.dataset.state = 'idle'
    button.textContent = label.idle
  }, 2200)
}

let loadSeq = 0
async function loadDoc() {
  const seq = ++loadSeq
  loading.value = true
  failed.value = false
  html.value = ''
  toc.value = []
  activeHeading.value = ''

  // 文档实体放在 content/docs 下：/docs/xxx.md 留给前端路由，
  // 否则静态服务器会直接返回 md 原文，刷新即"裸 Markdown"
  const file = activeFile.value
  const zhPath = `content/docs/${file}`
  const enPath = `content/docs/en/${file}`

  try {
    let markdown: string
    let fallbackNote = false
    const res = await fetch(`${import.meta.env.BASE_URL}${lang.value === 'en' ? enPath : zhPath}`)
    if (res.ok) {
      markdown = await res.text()
    } else if (lang.value === 'en') {
      // 英文缺失时回退中文
      const fallback = await fetch(`${import.meta.env.BASE_URL}${zhPath}`)
      if (!fallback.ok) throw new Error(String(fallback.status))
      markdown = await fallback.text()
      fallbackNote = true
    } else {
      throw new Error(String(res.status))
    }

    const rendered = await renderMd(markdown, fallbackNote)
    // 只有最新一次加载能写回页面，避免慢请求覆盖后切换的文档。
    if (seq !== loadSeq) return
    toc.value = rendered.toc
    html.value = rendered.html
  } catch {
    if (seq !== loadSeq) return
    failed.value = true
  } finally {
    if (seq === loadSeq) loading.value = false
  }

  if (seq !== loadSeq) return
  // 标题 id 与目录在 v-html 落地后才存在，必须等一次渲染
  await nextTick()
  if (seq !== loadSeq) return
  const hash = route.hash
  // 带锚点直接进站（/docs/design.md#架构）时，路由的 scrollBehavior 跑在正文之前，
  // 那时元素还不存在，这里补一次定位。旧式 #/docs/x.md 交给下面的兼容 watcher。
  if (hash && !hash.startsWith('#/docs/')) {
    goToSection(decodeDocPath(hash.slice(1)))
  }
  observeHeadings()
}

async function renderMd(md: string, fallbackNote: boolean): Promise<{ html: string; toc: TocItem[] }> {
  // 大文档（运维手册、接口规格等）解析是长任务：先让出主线程，再按需加载解析器。
  await whenIdle()
  const marked = await loadMarked()
  // 文档自身的 h1 与页面标题重复，去掉首个 h1（正文从 h2 开始层级也正确）
  const body = (marked.parse(md, { async: false }) as string)
    .replace(/^\s*<h1[^>]*>[\s\S]*?<\/h1>/, '')
    // 表格套一层滚动容器：宽表（环境变量全表）在窄屏上横向滚动，而不是把页面撑宽
    .replace(/<table>/g, '<div class="md-table"><table>')
    .replace(/<\/table>/g, '</table></div>')
  // 仓库内 md 链接改写为站内路由（点击由 onBodyClick 走前端路由）。
  // 未收录但位于仓库 docs/ 下的文档（如历史版本归档 docs/changelog/）：改链到 GitHub 原文，避免站内死链。
  // 其余未收录链接保持原样：能看出是外部/相对链接，而不是静默跳回「项目总览」。
  const rewritten = body.replace(/href="([^"]+\.md)(#[^"]*)?"/g, (_m, file: string, hash = '') => {
    const mapped = resolveDocLink(file)
    if (mapped) return `href="/docs/${mapped}${hash ?? ''}"`
    const repoPath = decodeDocPath(file.replace(/^(?:\.{1,2}\/|\/)+/, '').split('#')[0])
    if (/^docs\/.+\.md$/.test(repoPath)) return `href="${REPO}/blob/${BRANCH}/${repoPath}${hash ?? ''}"`
    return `href="${file}${hash ?? ''}"`
  })
  // 净化：marked 不净化输出 HTML，用 DOMPurify 去除 <script>、javascript: 链接、
  // 事件处理器等危险内容，防止文档被篡改后的存储型 XSS
  const safe = DOMPurify.sanitize(rewritten, { USE_PROFILES: { html: true } })
  const { html, toc: headings } = enhance(safe)
  const prefix = fallbackNote ? `<p class="docs-fallback">${t('docs.enMissing')}</p>` : ''
  return { html: prefix + html, toc: headings }
}

/** 文档内跳转走前端路由，避免整页刷新（静态托管下会 404）；代码块复制按钮也在这里委托 */
function onBodyClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  const copyButton = target?.closest?.('.md-code__copy') as HTMLElement | null
  if (copyButton) {
    void copyCode(copyButton)
    return
  }
  const link = target?.closest?.('a')
  if (!link) return
  const href = link.getAttribute('href') ?? ''
  if (/^\/docs\/[\w.-]+\.md(#.*)?$/.test(href)) {
    e.preventDefault()
    void router.push(href)
  }
}

watch([activeFile, lang], loadDoc, { immediate: true })

// 兼容旧的 #/docs/xxx.md 锚点写法
watch(
  () => route.hash,
  (hash) => {
    const m = hash.match(/^#\/docs\/(.+\.md)$/)
    if (m) void router.push({ path: `/docs/${m[1]}` })
  },
)
</script>

<template>
  <main class="mc-container mc-container--wide doc">
    <aside class="doc__side">
      <div class="doc__search">
        <UiIcon name="search" :size="14" class="doc__search-icon" />
        <input
          v-model="query"
          type="search"
          class="doc__search-input"
          :placeholder="t('docs.search')"
          :aria-label="t('docs.searchAria')"
          spellcheck="false"
        />
        <button
          v-if="query"
          class="doc__search-clear"
          type="button"
          :aria-label="t('docs.clearSearch')"
          @click="query = ''"
        >
          <UiIcon name="close" :size="12" />
        </button>
      </div>

      <nav class="doc__nav" :aria-label="t('docs.crumb')">
        <template v-for="(group, gi) in groups" :key="gi">
          <div v-if="group.title.zh" class="doc__group">{{ label(group.title) }}</div>
          <RouterLink
            v-for="item in group.items"
            :key="item.file"
            :to="`/docs/${item.file}`"
            class="doc__link"
            :class="{ 'is-on': item.file === activeFile }"
          >
            {{ label(item) }}
          </RouterLink>
        </template>
      </nav>
      <p v-if="matchCount === 0" class="doc__empty">{{ t('docs.noMatch') }}</p>
      <p class="doc__side-note">{{ t('docs.zhNote') }}</p>
    </aside>

    <article class="doc__main">
      <header class="mc-page-head doc__head">
        <p class="doc__crumb">{{ t('docs.crumb') }}</p>
        <h1 class="mc-page-head__title doc__title">{{ label(items[activeIndex] ?? items[0]) }}</h1>
        <p class="doc__desc">{{ descOf(items[activeIndex] ?? items[0]) }}</p>
      </header>

      <!-- 窄屏没有右侧目录的位置，收成一块可折叠的「本页目录」 -->
      <details v-if="toc.length > 1" class="doc__toc-fold">
        <summary class="doc__toc-summary">
          {{ t('docs.toc') }}
          <span v-if="activeHeadingText" class="doc__toc-current">{{ activeHeadingText }}</span>
        </summary>
        <nav class="doc__toc-nav" :aria-label="t('docs.toc')">
          <a
            v-for="h in toc"
            :key="h.id"
            :href="`#${h.id}`"
            class="doc__toc-link"
            :class="[`is-h${h.level}`, { 'is-on': h.id === activeHeading }]"
            @click.prevent="goToSection(h.id)"
          >
            {{ h.text }}
          </a>
        </nav>
      </details>

      <div class="md" @click="onBodyClick">
        <p v-if="loading" class="doc__loading">{{ t('docs.loading') }}</p>
        <p v-else-if="failed" class="doc__loading">{{ t('docs.failed') }}</p>
        <!-- eslint-disable-next-line vue/no-v-html -->
        <div v-else v-html="html" />
        <!-- 复制结果给屏幕阅读器：代码块里的按钮文案变化不一定被朗读 -->
        <p class="sr-only" role="status">{{ copyHint }}</p>
      </div>

      <nav class="doc__pager">
        <button
          v-if="prevItem"
          class="btn btn--ghost btn--sm"
          type="button"
          @click="router.push(`/docs/${prevItem.file}`)"
        >
          ← {{ label(prevItem) }}
        </button>
        <span v-else />
        <button
          v-if="nextItem"
          class="btn btn--ghost btn--sm"
          type="button"
          @click="router.push(`/docs/${nextItem.file}`)"
        >
          {{ label(nextItem) }} →
        </button>
      </nav>
    </article>

    <!-- 宽屏：右侧常驻目录（position: sticky），只在大屏出现 -->
    <aside v-if="toc.length > 1" class="doc__toc">
      <p class="doc__toc-title">{{ t('docs.toc') }}</p>
      <nav class="doc__toc-nav" :aria-label="t('docs.toc')">
        <a
          v-for="h in toc"
          :key="h.id"
          :href="`#${h.id}`"
          class="doc__toc-link"
          :class="[`is-h${h.level}`, { 'is-on': h.id === activeHeading }]"
          @click.prevent="goToSection(h.id)"
        >
          {{ h.text }}
        </a>
      </nav>
    </aside>
  </main>
</template>

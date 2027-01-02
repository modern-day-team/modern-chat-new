<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import CodeCard from '@/components/CodeCard.vue'
import ProductPreview from '@/components/ProductPreview.vue'
import UiIcon from '@/components/UiIcon.vue'
import { DESKTOP_VERSION, REPO, VERSION } from '@/links'

// 首页样式随路由分包加载，不阻塞首屏 HTML 解析
import '@/styles/home.css'

const { t } = useI18n()

/** 去掉高亮标签得到可复制的纯文本；用 DOMParser 解析后取 textContent，避免正则剥离不彻底 */
const plain = (html: string) => {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  return doc.body.textContent ?? ''
}

/* ---------------- 首屏 ---------------- */
const INSTALL = 'curl -fsSL https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh | bash'

type CopyState = 'idle' | 'done' | 'error'
const copyState = ref<CopyState>('idle')
let copyTimer: ReturnType<typeof setTimeout> | undefined

const copyHint = computed(() =>
  copyState.value === 'done' ? t('copy.done') : copyState.value === 'error' ? t('copy.error') : '',
)

async function copyInstall() {
  try {
    await navigator.clipboard.writeText(INSTALL)
    copyState.value = 'done'
  } catch {
    // 非安全上下文 / 无剪贴板权限：明确告诉用户手动选中，不静默失败
    copyState.value = 'error'
  }
  clearTimeout(copyTimer)
  copyTimer = setTimeout(() => (copyState.value = 'idle'), 2200)
}

const facts = computed(() => [t('hero.f1'), t('hero.f2'), t('hero.f3'), t('hero.f4')])

/* ---------------- 新版本亮点（v0.19.0） ---------------- */
const news = computed(() => [
  { icon: 'video', title: t('news.1t'), desc: t('news.1d') },
  { icon: 'settings', title: t('news.2t'), desc: t('news.2d') },
  { icon: 'lock', title: t('news.3t'), desc: t('news.3d') },
  { icon: 'monitor', title: t('news.4t'), desc: t('news.4d') },
  { icon: 'chat', title: t('news.5t'), desc: t('news.5d') },
  { icon: 'shield', title: t('news.6t'), desc: t('news.6d') },
])

/* ---------------- 能力（目前已有功能，三组各 4 项） ---------------- */
const capGroups = computed(() => [
  {
    title: t('cap.g1'),
    items: [
      { icon: 'image', title: t('cap.1t'), desc: t('cap.1d') },
      { icon: 'video', title: t('cap.2t'), desc: t('cap.2d') },
      { icon: 'users', title: t('cap.3t'), desc: t('cap.3d') },
      { icon: 'chat', title: t('cap.4t'), desc: t('cap.4d') },
    ],
  },
  {
    title: t('cap.g2'),
    items: [
      { icon: 'lock', title: t('cap.5t'), desc: t('cap.5d') },
      { icon: 'shield', title: t('cap.6t'), desc: t('cap.6d') },
      { icon: 'bolt', title: t('cap.7t'), desc: t('cap.7d') },
      { icon: 'settings', title: t('cap.8t'), desc: t('cap.8d') },
    ],
  },
  {
    title: t('cap.g3'),
    items: [
      { icon: 'terminal', title: t('cap.9t'), desc: t('cap.9d') },
      { icon: 'refresh', title: t('cap.10t'), desc: t('cap.10d') },
      { icon: 'puzzle', title: t('cap.11t'), desc: t('cap.11d') },
      { icon: 'monitor', title: t('cap.12t'), desc: t('cap.12d') },
    ],
  },
])

/* ---------------- 桌面客户端区块 ---------------- */
const deskFacts = computed(() => [
  { icon: 'monitor', label: 'Windows' },
  { icon: 'layers', label: 'macOS' },
  { icon: 'terminal', label: 'Linux' },
  { icon: 'cpu', label: 'x86_64 · arm64' },
  { icon: 'puzzle', label: t('desk.f1') },
  { icon: 'shield', label: t('desk.f2') },
])

/** 快速开始：把长安装命令拆成三步，降低首次部署的心理门槛 */
const steps = computed(() => [
  { icon: 'terminal', title: t('start.1t'), desc: t('start.1d'), hint: t('start.1h') },
  { icon: 'server', title: t('start.2t'), desc: t('start.2d'), hint: t('start.2h') },
  { icon: 'users', title: t('start.3t'), desc: t('start.3d'), hint: t('start.3h') },
])

/* ---------------- 插件 ---------------- */
/** 代码块里的注释与示例文案也要跟着语言走，否则英文页里全是中文注释 */
const com = (key: string) => `<span class="tok-com">${t(key)}</span>`
const str = (s: string) => `<span class="tok-str">${s}</span>`

const pluginHtml = computed(() => `${com('plug.codeManifest')}
{
  <span class="tok-key">"name"</span>: ${str('"weather-demo"')},
  <span class="tok-key">"version"</span>: ${str('"1.0.0"')},
  <span class="tok-key">"permissions"</span>: [
    ${str('"ui:panel"')}, ${str('"message:render"')}, ${str('"storage"')}
  ],
  <span class="tok-key">"allowedHosts"</span>: [${str('"*.openweathermap.org"')}]
}
<span class="tok-com">*/</span>

<span class="tok-key">function</span> <span class="tok-fn">__mcActivate</span>(api) {
  ${com('plug.codePanel')}
  api.<span class="tok-fn">addSidePanel</span>({
    title: ${str(`'${t('plug.codeTitle')}'`)},
    body: [
      {
        component: ${str("'text'")},
        props: { content: ${str(`'${t('plug.codeCity')}'`)} },
      },
      {
        component: ${str("'button'")},
        props: { text: ${str(`'${t('plug.codeRefresh')}'`)} },
        action: ${str("'refresh'")},
      },
    ],
  })
}`)

const security = computed(() => [
  { t: t('plug.s1t'), d: t('plug.s1d') },
  { t: t('plug.s2t'), d: t('plug.s2d') },
  { t: t('plug.s3t'), d: t('plug.s3d') },
  { t: t('plug.s4t'), d: t('plug.s4d') },
])

const whitelist = ['text', 'image', 'button', 'input', 'card', 'list', 'divider', 'link']

const perms = computed(() => [
  { name: 'message:read', desc: t('plug.p1') },
  { name: 'message:send', desc: t('plug.p2') },
  { name: 'message:render', desc: t('plug.p3') },
  { name: 'ui:panel', desc: t('plug.p4') },
  { name: 'storage', desc: t('plug.p5') },
  { name: 'net', desc: t('plug.p6') },
])

/* ---------------- 部署 ---------------- */
type TabKey = 'script' | 'docker' | 'manual'
const tab = ref<TabKey>('script')

const tabCode = computed<Record<TabKey, { name: string; html: string }>>(() => ({
  script: {
    name: 'install.sh',
    html: `${com('dep.c1')}
curl -fsSL ${str('https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh')} | bash

${com('dep.c2')}
${com('dep.c3')}`,
  },
  docker: {
    name: 'docker-compose.yml',
    html: `docker compose up -d --build           <span class="tok-com">${t('dep.c4')}</span>

cd web && npm install && npm run dev   <span class="tok-com">${t('dep.c5')}</span>

<span class="tok-com">${t('dep.c6')}</span>`,
  },
  manual: {
    name: 'terminal',
    html: `<span class="tok-com">${t('dep.c7')}</span>
cd server
cp .env.example .env       <span class="tok-com"># DB_DSN / JWT_SECRET / FRONTEND_URL</span>
go run ./cmd/server        <span class="tok-com"># :8080</span>

<span class="tok-com">${t('dep.c9')}</span>
cd ../web && npm install && npm run dev`,
  },
}))

const tabs = computed(() => [
  { key: 'script' as const, label: t('dep.tabScript') },
  { key: 'docker' as const, label: t('dep.tabDocker') },
  { key: 'manual' as const, label: t('dep.tabManual') },
])

/** 部署标签支持左右方向键 / Home / End，符合 tablist 的键盘约定 */
function onTabKey(e: KeyboardEvent, index: number) {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return
  e.preventDefault()
  const last = tabs.value.length - 1
  const next =
    e.key === 'ArrowLeft'
      ? (index - 1 + tabs.value.length) % tabs.value.length
      : e.key === 'ArrowRight'
        ? (index + 1) % tabs.value.length
        : e.key === 'Home'
          ? 0
          : last
  tab.value = tabs.value[next].key
  const buttons = (e.currentTarget as HTMLElement).parentElement?.querySelectorAll<HTMLButtonElement>(
    '[role="tab"]',
  )
  buttons?.[next]?.focus()
}

const ops = computed(() => [
  { icon: 'shield', title: t('dep.o1t'), desc: t('dep.o1d') },
  { icon: 'refresh', title: t('dep.o2t'), desc: t('dep.o2d') },
  { icon: 'cpu', title: t('dep.o3t'), desc: t('dep.o3d') },
  { icon: 'server', title: t('dep.o4t'), desc: t('dep.o4d') },
])

/* ---------------- 生态 ---------------- */
const eco = computed(() => [
  {
    icon: 'book',
    title: t('eco.1t'),
    desc: t('eco.1d'),
    to: '/docs',
    external: false,
  },
  {
    icon: 'puzzle',
    title: t('eco.2t'),
    desc: t('eco.2d'),
    to: '/plugins',
    external: false,
  },
  {
    icon: 'lifetime',
    title: t('eco.3t'),
    desc: t('eco.3d'),
    to: '/docs/changelog.md',
    external: false,
  },
  {
    icon: 'globe',
    title: t('eco.4t'),
    desc: t('eco.4d'),
    to: REPO,
    external: true,
  },
])
/* ---------------- 部署清单生成器 ---------------- */
const domain = ref('')
const dbMode = ref<'new' | 'existing'>('new')
const keepBackup = ref(true)
const checking = ref(false)
const domainError = ref('')
const formError = ref('')
const result = ref<{ domain: string; items: { text: string; ok: boolean }[] } | null>(null)
let checkTimer: ReturnType<typeof setTimeout> | undefined

const DOMAIN_RE = /^(?=.{1,253}$)(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$/
const IPV4_RE = /^(\d{1,3}\.){3}\d{1,3}$/

function validateDomain(value: string) {
  if (!value) return t('check.errRequired')
  if (DOMAIN_RE.test(value)) return ''
  if (IPV4_RE.test(value) && value.split('.').every((n) => Number(n) <= 255)) return ''
  return t('check.errDomain')
}

function clearResult() {
  if (!result.value && !formError.value) return
  result.value = null
  formError.value = ''
  domainError.value = ''
}

function resetChecklist() {
  clearTimeout(checkTimer)
  domain.value = ''
  dbMode.value = 'new'
  keepBackup.value = true
  checking.value = false
  clearResult()
}

function generateChecklist() {
  domainError.value = validateDomain(domain.value)
  if (domainError.value) {
    formError.value = t('check.errSubmit')
    result.value = null
    return
  }
  formError.value = ''
  result.value = null
  checking.value = true
  clearTimeout(checkTimer)
  checkTimer = setTimeout(() => {
    checking.value = false
    result.value = {
      domain: domain.value,
      items: [
        { text: t('check.r1'), ok: true },
        { text: t(dbMode.value === 'new' ? 'check.r2new' : 'check.r2existing'), ok: true },
        { text: t('check.r3'), ok: true },
        { text: t(keepBackup.value ? 'check.r4on' : 'check.r4off'), ok: keepBackup.value },
        { text: t('check.r5'), ok: true },
      ],
    }
  }, 650)
}

/* ---------------- 常见问题 ---------------- */
const faqs = computed(() => [
  { q: t('faq.1q'), a: t('faq.1a') },
  { q: t('faq.2q'), a: t('faq.2a') },
  { q: t('faq.3q'), a: t('faq.3a') },
  { q: t('faq.4q'), a: t('faq.4a') },
])

onBeforeUnmount(() => {
  clearTimeout(copyTimer)
  clearTimeout(checkTimer)
})
</script>

<template>
  <main>
    <!-- ============ 首屏 ============ -->
    <section class="hero">
      <div class="hero__backdrop" aria-hidden="true" />
      <div class="mc-container hero__grid mc-grid">
        <div class="hero__inner mc-col-5">
          <p class="hero__eyebrow">
            <span class="pill">{{ t('hero.badge') }}</span>
            {{ t('hero.eyebrow') }}
          </p>

          <h1>{{ t('hero.h1a') }}<span>{{ t('hero.h1b') }}</span></h1>
          <p class="hero__sub">{{ t('hero.sub') }}</p>

          <div class="hero__cta">
            <a class="btn btn--primary btn--lg" href="#deploy">
              {{ t('hero.ctaStart') }}
              <UiIcon name="arrow-right" :size="16" />
            </a>
            <RouterLink class="btn btn--ghost btn--lg" to="/download">
              <UiIcon name="download" :size="16" />
              {{ t('hero.ctaDownload') }}
            </RouterLink>
            <RouterLink class="btn btn--ghost btn--lg" to="/docs">{{ t('hero.ctaDocs') }}</RouterLink>
          </div>

          <div class="hero__install">
            <code class="mono"><span class="tok-prompt">$</span>{{ INSTALL }}</code>
            <button
              class="hero__copy"
              type="button"
              :class="{ 'is-done': copyState === 'done', 'is-error': copyState === 'error' }"
              :aria-label="t('copy.action')"
              :title="copyHint || t('copy.action')"
              @click="copyInstall"
            >
              <UiIcon :name="copyState === 'done' ? 'check' : 'copy'" :size="14" />
            </button>
            <span v-if="copyHint" class="sr-only" role="status">{{ copyHint }}</span>
          </div>

          <div class="hero__facts">
            <span v-for="f in facts" :key="f">{{ f }}</span>
          </div>
        </div>

        <div class="hero__stage mc-col-7">
          <ProductPreview />
        </div>
      </div>
    </section>

    <!-- ============ 新版本亮点 ============ -->
    <section id="whats-new" class="section section--tint">
      <div class="mc-container">
        <div class="news__head">
          <div class="sec-head">
            <p class="eyebrow">{{ t('news.eyebrow') }}</p>
            <h2>{{ t('news.title', { version: VERSION }) }}</h2>
            <p>{{ t('news.sub') }}</p>
          </div>
          <RouterLink class="btn btn--ghost" to="/docs/changelog.md">
            {{ t('news.changelog') }}
            <UiIcon name="arrow-right" :size="15" />
          </RouterLink>
        </div>

        <ul class="news__list">
          <li v-for="n in news" :key="n.title" class="news__item">
            <span class="news__icon"><UiIcon :name="n.icon" :size="17" /></span>
            <h3>{{ n.title }}</h3>
            <p>{{ n.desc }}</p>
          </li>
        </ul>
      </div>
    </section>

    <!-- ============ 能力 ============ -->
    <section id="capabilities" class="section section--plain">
      <div class="mc-container cap">
        <div class="cap__side">
          <p class="eyebrow">{{ t('cap.eyebrow') }}</p>
          <h2>{{ t('cap.title') }}</h2>
          <p>{{ t('cap.desc') }}</p>
          <RouterLink class="link-arrow" to="/docs/design.md">
            {{ t('cap.more') }}
            <UiIcon name="arrow-right" :size="15" />
          </RouterLink>
        </div>

        <div class="cap__groups">
          <div v-for="g in capGroups" :key="g.title" class="cap__group">
            <p class="cap__group-title">{{ g.title }}</p>
            <ul class="cap__list">
              <li v-for="item in g.items" :key="item.title" class="cap__item">
                <span class="cap__icon"><UiIcon :name="item.icon" :size="17" /></span>
                <div>
                  <h3>{{ item.title }}</h3>
                  <p>{{ item.desc }}</p>
                </div>
              </li>
            </ul>
          </div>
        </div>
      </div>
    </section>

    <!-- ============ 桌面客户端 ============ -->
    <section id="desktop" class="section section--tint">
      <div class="mc-container">
        <div class="desk">
          <div class="desk__text">
            <p class="eyebrow">{{ t('desk.eyebrow') }}</p>
            <h2>{{ t('desk.title', { version: DESKTOP_VERSION }) }}</h2>
            <p>{{ t('desk.sub') }}</p>
            <div class="desk__actions">
              <RouterLink class="btn btn--primary" to="/download">
                <UiIcon name="download" :size="16" />
                {{ t('desk.cta') }}
              </RouterLink>
              <RouterLink class="link-arrow" to="/download">
                {{ t('desk.more') }}
                <UiIcon name="arrow-right" :size="15" />
              </RouterLink>
            </div>
          </div>

          <ul class="desk__facts">
            <li v-for="f in deskFacts" :key="f.label">
              <UiIcon :name="f.icon" :size="16" />
              <span>{{ f.label }}</span>
            </li>
          </ul>
        </div>
      </div>
    </section>

    <!-- ============ 快速开始 ============ -->
    <section id="start" class="section section--tint">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('start.eyebrow') }}</p>
          <h2>{{ t('start.title') }}</h2>
          <p>{{ t('start.sub') }}</p>
        </div>

        <ol class="start">
          <li v-for="(s, i) in steps" :key="s.title" class="start__step">
            <span class="start__n mono">0{{ i + 1 }}</span>
            <span class="start__icon"><UiIcon :name="s.icon" :size="18" /></span>
            <div class="start__text">
              <h3>{{ s.title }}</h3>
              <p>{{ s.desc }}</p>
            </div>
            <span class="start__hint">{{ s.hint }}</span>
          </li>
        </ol>
      </div>
    </section>

    <!-- ============ 插件系统 ============ -->
    <section id="plugins" class="section section--tint">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('plug.eyebrow') }}</p>
          <h2>{{ t('plug.title') }}</h2>
          <p>{{ t('plug.sub') }}</p>
        </div>

        <div class="plug mc-grid">
          <CodeCard class="plug__code mc-col-7" name="weather.plugin.js" :html="pluginHtml" :raw="plain(pluginHtml)" />

          <div class="plug__side mc-col-5">
            <div class="plug__block">
              <h3>{{ t('plug.model') }}</h3>
              <ul class="plug__checks">
                <li v-for="s in security" :key="s.t">
                  <UiIcon name="check" :size="15" />
                  <span><b>{{ s.t }}</b> — {{ s.d }}</span>
                </li>
              </ul>
            </div>

            <div class="plug__block">
              <h3>{{ t('plug.uiTitle') }}</h3>
              <p class="plug__hint">{{ t('plug.uiDesc') }}</p>
              <div class="plug__chips">
                <span v-for="w in whitelist" :key="w" class="chip">{{ w }}</span>
              </div>
            </div>

            <div class="plug__block">
              <h3>{{ t('plug.permTitle') }}</h3>
              <div class="table-wrap plug__table">
                <table class="spec">
                  <thead>
                    <tr>
                      <th>{{ t('plug.permCol') }}</th>
                      <th>{{ t('plug.permWhat') }}</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="p in perms" :key="p.name">
                      <td>{{ p.name }}</td>
                      <td>{{ p.desc }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>

    <!-- ============ 部署 ============ -->
    <section id="deploy" class="section">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('dep.eyebrow') }}</p>
          <h2>{{ t('dep.title') }}</h2>
          <p>{{ t('dep.sub') }}</p>
        </div>

        <div class="dep">
          <div>
            <div class="tabs" role="tablist">
              <button
                v-for="(x, i) in tabs"
                :key="x.key"
                :id="`dep-tab-${x.key}`"
                class="tabs__btn"
                :class="{ 'is-on': tab === x.key }"
                type="button"
                role="tab"
                :aria-selected="tab === x.key"
                :aria-controls="`dep-panel-${x.key}`"
                :tabindex="tab === x.key ? 0 : -1"
                @click="tab = x.key"
                @keydown="onTabKey($event, i)"
              >
                {{ x.label }}
              </button>
            </div>
            <div
              :id="`dep-panel-${tab}`"
              role="tabpanel"
              :aria-labelledby="`dep-tab-${tab}`"
              tabindex="0"
            >
              <CodeCard
                :name="tabCode[tab].name"
                :html="tabCode[tab].html"
                :raw="plain(tabCode[tab].html)"
              />
            </div>
            <p class="dep__note">{{ t('dep.note') }}</p>
          </div>

          <ul class="dep__checks mc-grid">
            <li v-for="o in ops" :key="o.title" class="mc-col-3">
              <UiIcon :name="o.icon" :size="16" />
              <div>
                <h3>{{ o.title }}</h3>
                <p>{{ o.desc }}</p>
              </div>
            </li>
          </ul>
        </div>
      </div>
    </section>

    <!-- ============ 部署清单 ============ -->
    <section id="checklist" class="section section--tint">
      <div class="mc-container check">
        <div class="check__intro">
          <p class="eyebrow">{{ t('check.eyebrow') }}</p>
          <h2>{{ t('check.title') }}</h2>
          <p>{{ t('check.sub') }}</p>
          <ul class="check__notes">
            <li><UiIcon name="check" :size="14" />{{ t('check.note1') }}</li>
            <li><UiIcon name="check" :size="14" />{{ t('check.note2') }}</li>
          </ul>
        </div>

        <form class="check__form" novalidate @submit.prevent="generateChecklist">
          <label class="field" :class="{ 'is-error': domainError }">
            <span class="field__label">{{ t('check.domainLabel') }}</span>
            <input
              v-model.trim="domain"
              type="text"
              autocomplete="url"
              spellcheck="false"
              :placeholder="t('check.domainPlaceholder')"
              :aria-invalid="!!domainError"
              aria-describedby="check-domain-hint"
              @input="clearResult"
            />
            <span v-if="domainError" id="check-domain-hint" class="field__error">{{ domainError }}</span>
            <span v-else id="check-domain-hint" class="field__hint">{{ t('check.domainHint') }}</span>
          </label>

          <label class="field">
            <span class="field__label">{{ t('check.dbLabel') }}</span>
            <select v-model="dbMode" @change="clearResult">
              <option value="new">{{ t('check.dbNew') }}</option>
              <option value="existing">{{ t('check.dbExisting') }}</option>
            </select>
          </label>

          <label class="check__toggle">
            <input v-model="keepBackup" type="checkbox" @change="clearResult" />
            <span>{{ t('check.backup') }}</span>
          </label>

          <div class="check__actions">
            <button
              class="btn btn--primary"
              type="submit"
              :class="{ 'is-loading': checking }"
              :disabled="checking"
            >
              <UiIcon v-if="checking" name="refresh" :size="15" class="is-spin" />
              {{ checking ? t('check.generating') : t('check.generate') }}
            </button>
            <button class="btn btn--quiet" type="button" :disabled="checking" @click="resetChecklist">
              {{ t('check.reset') }}
            </button>
          </div>

          <p v-if="formError" class="check__form-error" role="alert">{{ formError }}</p>
        </form>

        <div class="check__result" aria-live="polite">
          <div v-if="checking" class="state state--loading">
            <span class="state__spinner"><UiIcon name="refresh" :size="18" class="is-spin" /></span>
            <p>{{ t('check.loading') }}</p>
            <div class="skeleton" aria-hidden="true"><i /><i /><i /><i /></div>
          </div>

          <div v-else-if="result" class="result">
            <div class="result__head">
              <span class="pill pill--brand"><UiIcon name="check" :size="13" />{{ t('check.ready') }}</span>
              <span class="mono result__domain">{{ result.domain }}</span>
            </div>
            <ul class="result__list">
              <li v-for="item in result.items" :key="item.text" :class="{ 'is-off': !item.ok }">
                <UiIcon :name="item.ok ? 'check' : 'close'" :size="14" />
                <span>{{ item.text }}</span>
              </li>
            </ul>
            <RouterLink class="link-arrow" to="/docs/getting-started.md">
              {{ t('check.openDocs') }}
              <UiIcon name="arrow-right" :size="15" />
            </RouterLink>
          </div>

          <div v-else class="state state--empty">
            <span class="state__icon"><UiIcon name="file" :size="22" /></span>
            <p class="state__title">{{ t('check.emptyTitle') }}</p>
            <p class="state__desc">{{ t('check.emptyDesc') }}</p>
          </div>
        </div>
      </div>
    </section>

    <!-- ============ 生态 ============ -->
    <section class="section section--tint">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('eco.eyebrow') }}</p>
          <h2>{{ t('eco.title') }}</h2>
        </div>

        <div class="eco">
          <component
            :is="e.external ? 'a' : RouterLink"
            v-for="e in eco"
            :key="e.title"
            class="eco__row"
            :to="e.external ? undefined : e.to"
            :href="e.external ? e.to : undefined"
            :target="e.external ? '_blank' : undefined"
            :rel="e.external ? 'noopener' : undefined"
          >
            <span class="eco__icon"><UiIcon :name="e.icon" :size="17" /></span>
            <span class="eco__text">
              <h3>{{ e.title }}</h3>
              <p>{{ e.desc }}</p>
            </span>
            <UiIcon class="eco__arrow" :name="e.external ? 'arrow-up-right' : 'arrow-right'" :size="16" />
          </component>
        </div>
      </div>
    </section>

    <!-- ============ 常见问题 ============ -->
    <section id="faq" class="section">
      <div class="mc-container faq">
        <div class="sec-head">
          <p class="eyebrow">{{ t('faq.eyebrow') }}</p>
          <h2>{{ t('faq.title') }}</h2>
          <p>{{ t('faq.sub') }}</p>
        </div>
        <div class="faq__list">
          <details v-for="f in faqs" :key="f.q" class="faq__item">
            <summary>
              <span>{{ f.q }}</span>
              <UiIcon name="plus" :size="16" class="faq__chevron" />
            </summary>
            <p>{{ f.a }}</p>
          </details>
        </div>
      </div>
    </section>

    <!-- ============ 收尾 ============ -->
    <section class="band">
      <div class="mc-container band__inner mc-row mc-row--between mc-row--wide">
        <div>
          <h2>{{ t('band.title') }}</h2>
          <p>{{ t('band.sub') }}</p>
        </div>
        <div class="band__cta">
          <a class="btn btn--primary" href="#deploy">{{ t('band.cta') }}</a>
          <RouterLink class="btn btn--ghost" to="/docs/getting-started.md">
            {{ t('hero.ctaDocs') }}
          </RouterLink>
        </div>
      </div>
    </section>
  </main>
</template>

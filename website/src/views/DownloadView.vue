<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

import UiIcon from '@/components/UiIcon.vue'
import { CHAT_APP, DESKTOP_RELEASE, DESKTOP_REPO, DESKTOP_VERSION } from '@/links'
import {
  DESKTOP_ASSETS,
  detectPlatform,
  downloadRoutes,
  findAsset,
  formatSize,
  pickFastest,
  probeRoute,
  refineArch,
  routeUrl,
  type DesktopArch,
  type ProbeResult,
  type RouteId,
} from '@/lib/desktopClient'

import '@/styles/download.css'

const { t } = useI18n()

/* ---------------- 系统识别 ---------------- */
const detected = detectPlatform()
const os = detected.os

/** 架构：先按 UA 推断，Chromium 下再用高熵字段纠正；用户手动切换后不再覆盖 */
const arch = ref<DesktopArch>(detected.arch)
const archTouched = ref(false)

const asset = computed(() => (os ? findAsset(os, arch.value) : undefined))

const osLabel = computed(() => {
  if (os === 'windows') return 'Windows'
  if (os === 'macos') return 'macOS'
  if (os === 'linux') return 'Linux'
  return ''
})

const archLabel = computed(() => (arch.value === 'arm64' ? 'arm64' : 'x86_64'))

function onArch(next: DesktopArch) {
  if (arch.value === next) return
  archTouched.value = true
  arch.value = next
}

/* ---------------- 线路测速与下载 ---------------- */
type Phase = 'idle' | 'testing' | 'ready'
const phase = ref<Phase>('idle')
const probes = ref<ProbeResult[]>([])
const route = ref<RouteId>('direct')
const started = ref(false)
let runId = 0

const routeLabel = computed(() => (route.value === 'direct' ? t('dl.routeDirect') : t('dl.routeProxy')))
const routeMs = computed(() => probes.value.find((p) => p.id === route.value)?.ms ?? 0)
/** 选中的线路是否测速成功：全部失败时回退直连，提示文案要说明「测速未完成」而不是显示超时毫秒数 */
const chosenOk = computed(() => probes.value.find((p) => p.id === route.value)?.ok ?? false)

/** 测速：并发探测直连与两个加速代理，取首字节最快的那条；全部失败回退直连 */
async function runSpeedTest() {
  if (!asset.value) return
  const id = ++runId
  phase.value = 'testing'
  probes.value = []
  started.value = false
  const results = await Promise.all(downloadRoutes(asset.value.file).map((r) => probeRoute(r)))
  if (id !== runId) return
  probes.value = results
  route.value = pickFastest(results)
  phase.value = 'ready'
}

function triggerDownload(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.rel = 'noopener'
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

function startDownload() {
  if (!asset.value || phase.value !== 'ready') return
  triggerDownload(routeUrl(route.value, asset.value.file))
  started.value = true
}

function downloadVia(id: RouteId) {
  if (!asset.value) return
  triggerDownload(routeUrl(id, asset.value.file))
  started.value = true
}

onMounted(async () => {
  if (!os) return
  const refined = await refineArch()
  if (refined && !archTouched.value) arch.value = refined
  void runSpeedTest()
})

onBeforeUnmount(() => {
  runId += 1
})

/* ---------------- 页面内容 ---------------- */
const features = computed(() => [
  { icon: 'chat', title: t('dl.f1t'), desc: t('dl.f1d') },
  { icon: 'cpu', title: t('dl.f2t'), desc: t('dl.f2d') },
  { icon: 'puzzle', title: t('dl.f3t'), desc: t('dl.f3d') },
  { icon: 'wand', title: t('dl.f4t'), desc: t('dl.f4d') },
  { icon: 'settings', title: t('dl.f5t'), desc: t('dl.f5d') },
  { icon: 'shield', title: t('dl.f6t'), desc: t('dl.f6d') },
  { icon: 'layers', title: t('dl.f7t'), desc: t('dl.f7d') },
  { icon: 'download', title: t('dl.f8t'), desc: t('dl.f8d') },
])

const installs = computed(() => [
  { os: 'Windows', icon: 'monitor', desc: t('dl.installWin') },
  { os: 'macOS', icon: 'layers', desc: t('dl.installMac') },
  { os: 'Linux', icon: 'terminal', desc: t('dl.installLinux') },
])
</script>

<template>
  <main class="dl">
    <!-- ============ 首屏：系统识别 + 一键下载 ============ -->
    <section class="dl-hero">
      <div class="dl-hero__backdrop" aria-hidden="true" />
      <div class="mc-container">
        <p class="eyebrow">{{ t('dl.eyebrow') }}</p>
        <h1>{{ t('dl.title', { version: DESKTOP_VERSION }) }}</h1>
        <p class="dl-hero__sub">{{ t('dl.sub') }}</p>

        <div class="dl-card">
          <!-- 支持的系统：显示「下载 {Windows/macOS/Linux} 版本」 -->
          <template v-if="asset">
            <div class="dl-card__head">
              <span class="pill pill--brand">
                <UiIcon name="monitor" :size="13" />
                {{ t('dl.detected', { os: osLabel, arch: archLabel }) }}
              </span>
              <span class="pill pill--mono">{{ t('dl.version', { version: DESKTOP_VERSION }) }}</span>
            </div>

            <div class="dl-arch" role="group" :aria-label="t('dl.arch')">
              <button
                class="dl-arch__btn"
                :class="{ 'is-on': arch === 'x64' }"
                type="button"
                :aria-pressed="arch === 'x64'"
                @click="onArch('x64')"
              >
                {{ t('dl.archX64') }}
              </button>
              <button
                class="dl-arch__btn"
                :class="{ 'is-on': arch === 'arm64' }"
                type="button"
                :aria-pressed="arch === 'arm64'"
                @click="onArch('arm64')"
              >
                {{ t('dl.archArm64') }}
              </button>
            </div>

            <button
              class="btn btn--primary btn--lg dl-card__btn"
              type="button"
              :disabled="phase !== 'ready'"
              @click="startDownload"
            >
              <UiIcon
                :name="phase === 'ready' ? 'download' : 'refresh'"
                :size="18"
                :class="{ 'is-spin': phase !== 'ready' }"
              />
              {{ phase === 'ready' ? t('dl.btn', { os: osLabel }) : t('dl.testing') }}
            </button>

            <p class="dl-card__status" role="status" aria-live="polite">
              <template v-if="phase === 'testing'">{{ t('dl.testingHint') }}</template>
              <template v-else-if="phase === 'ready'">
                {{
                  chosenOk
                    ? t('dl.routeChosen', { route: routeLabel, ms: routeMs })
                    : t('dl.routeFallback')
                }}
              </template>
              <template v-else>{{ t('dl.testingHint') }}</template>
            </p>

            <p class="dl-card__file mono">{{ asset.file }} · {{ formatSize(asset.size) }}</p>

            <p v-if="started" class="dl-card__started" role="status">
              {{ t('dl.started', { file: asset.file }) }}
            </p>

            <div class="dl-card__alt">
              <button class="dl-link" type="button" @click="runSpeedTest">
                <UiIcon name="refresh" :size="14" />
                {{ t('dl.retest') }}
              </button>
              <button class="dl-link" type="button" @click="downloadVia('direct')">
                <UiIcon name="download" :size="14" />
                {{ t('dl.direct') }}
              </button>
              <button class="dl-link" type="button" @click="downloadVia('gh-proxy')">
                <UiIcon name="bolt" :size="14" />
                {{ t('dl.proxy') }}
              </button>
              <a class="dl-link" :href="DESKTOP_RELEASE" target="_blank" rel="noopener">
                {{ t('dl.release') }}
                <UiIcon name="arrow-up-right" :size="14" />
              </a>
            </div>
          </template>

          <!-- 不支持的系统（手机 / 平板 / 其他）：只给发布页入口 -->
          <div v-else class="dl-fallback">
            <span class="dl-fallback__icon"><UiIcon name="download" :size="24" /></span>
            <h2>{{ t('dl.fallbackTitle') }}</h2>
            <p>{{ t('dl.fallbackDesc') }}</p>
            <a class="btn btn--primary btn--lg" :href="DESKTOP_RELEASE" target="_blank" rel="noopener">
              {{ t('dl.releaseLink') }}
              <UiIcon name="arrow-right" :size="16" />
            </a>
          </div>
        </div>

        <p class="dl-hero__note">{{ t('dl.note', { version: DESKTOP_VERSION }) }}</p>
      </div>
    </section>

    <!-- ============ 客户端支持什么 ============ -->
    <section id="features" class="section section--plain">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('dl.featuresEyebrow') }}</p>
          <h2>{{ t('dl.featuresTitle') }}</h2>
          <p>{{ t('dl.featuresSub') }}</p>
        </div>

        <ul class="dl-feats">
          <li v-for="f in features" :key="f.title" class="dl-feat">
            <span class="dl-feat__icon"><UiIcon :name="f.icon" :size="17" /></span>
            <h3>{{ f.title }}</h3>
            <p>{{ f.desc }}</p>
          </li>
        </ul>

        <div class="dl-web">
          <div>
            <h3>{{ t('dl.webTitle') }}</h3>
            <p>{{ t('dl.webDesc') }}</p>
          </div>
          <a class="btn btn--ghost" :href="CHAT_APP">
            {{ t('dl.webCta') }}
            <UiIcon name="arrow-right" :size="15" />
          </a>
        </div>
      </div>
    </section>

    <!-- ============ 安装说明 ============ -->
    <section class="section section--tint">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ t('dl.installEyebrow') }}</p>
          <h2>{{ t('dl.installTitle') }}</h2>
        </div>
        <ul class="dl-installs">
          <li v-for="i in installs" :key="i.os" class="dl-install">
            <span class="dl-install__head">
              <UiIcon :name="i.icon" :size="16" />
              <b>{{ i.os }}</b>
            </span>
            <p>{{ i.desc }}</p>
          </li>
        </ul>
      </div>
    </section>

    <!-- ============ 全部版本 ============ -->
    <section id="all" class="section">
      <div class="mc-container">
        <div class="sec-head">
          <p class="eyebrow">{{ DESKTOP_VERSION }}</p>
          <h2>{{ t('dl.allTitle') }}</h2>
          <p>{{ t('dl.allSub') }}</p>
        </div>

        <div class="table-wrap dl-table">
          <table class="spec">
            <thead>
              <tr>
                <th>{{ t('dl.colOs') }}</th>
                <th>{{ t('dl.colArch') }}</th>
                <th>{{ t('dl.colPkg') }}</th>
                <th>{{ t('dl.colArchive') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in DESKTOP_ASSETS" :key="a.file">
                <td>
                  {{
                    a.os === 'windows' ? 'Windows' : a.os === 'macos' ? 'macOS' : 'Linux'
                  }}
                </td>
                <td class="mono">{{ a.arch === 'arm64' ? 'arm64' : 'x86_64' }}</td>
                <td>
                  <a :href="routeUrl(route, a.file)" rel="noopener">
                    {{ a.file.split('.').pop() }}
                    <span class="dl-table__size">{{ formatSize(a.size) }}</span>
                  </a>
                </td>
                <td>
                  <a :href="routeUrl(route, a.archive)" rel="noopener">
                    {{ t('dl.archive') }}
                    <span class="dl-table__size">{{ formatSize(a.archiveSize) }}</span>
                  </a>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <p class="dl-table__foot">
          <RouterLink class="link-arrow" :to="{ path: '/', hash: '#capabilities' }">
            {{ t('dl.moreFeatures') }}
            <UiIcon name="arrow-right" :size="15" />
          </RouterLink>
          <a class="link-arrow" :href="DESKTOP_REPO" target="_blank" rel="noopener">
            {{ t('dl.repo') }}
            <UiIcon name="arrow-up-right" :size="15" />
          </a>
        </p>
      </div>
    </section>
  </main>
</template>

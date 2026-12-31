<script setup lang="ts">
/**
 * 扫码登录确认页（手机端）：桌面二维码内容指向本页 /qr/<token>。
 *
 * - 本机已登录：展示确认卡片，确认后调 qr/confirm 授权桌面登录；
 * - 本机未登录：提示先登录再回来（redirect 记住本页，登录后原路返回）；
 * - 票据无效/过期（400）：提示到桌面端重新生成。
 */
import UiButton from '@/components/ui/UiButton.vue'
import AuthScene from '@/components/common/AuthScene.vue'
import QuickPrefs from '@/components/common/QuickPrefs.vue'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from '@/components/ui/feedback'

import { authApi } from '@/api'
import { useAppI18n } from '@/composables/useAppI18n'
import { useAuthStore } from '@/stores/auth'
import { useSiteStore } from '@/stores/site'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const site = useSiteStore()
const { t } = useAppI18n()

const token = typeof route.params.token === 'string' ? route.params.token : ''
/** 本机是否已有登录态（扫码确认的前提） */
const logged = computed(() => !!auth.token)
const brandIconUrl = `${import.meta.env.BASE_URL}icon-192.png`
const siteName = computed(() => (site.loaded ? site.config.name : t('app.name')))

// 手机扫码打开本页是全新加载：token 在本地，user 还在内存外。
// 不补拉一次 /me，确认文案里的账号名会是空（"账号：）"）。
onMounted(() => {
  if (auth.token && !auth.user) {
    void auth.fetchMe().catch(() => undefined)
  }
})

const confirming = ref(false)
const ok = ref(false)
const failed = ref(false)

async function confirm() {
  if (!token) {
    failed.value = true
    return
  }
  confirming.value = true
  try {
    await authApi.qrConfirm(token)
    ok.value = true
    void MessagePlugin.success(t('auth.qrPhoneOk'))
  } catch {
    failed.value = true
  } finally {
    confirming.value = false
  }
}

/** 未登录时先去登录，登录后回本页继续确认 */
function goLogin() {
  void router.replace({ name: 'login', query: { redirect: route.fullPath } })
}
</script>

<template>
  <div class="mc-qr">
    <AuthScene />
    <div class="mc-qr__top">
      <QuickPrefs />
    </div>
    <main class="mc-container mc-container--narrow">
      <div class="mc-qr__card">
        <div class="mc-qr__brand">
          <img class="mc-qr__mark" :src="brandIconUrl" alt="" width="32" height="32" />
          <span class="mc-qr__product">{{ siteName }}</span>
        </div>
        <h1 class="mc-qr__title">{{ t('auth.qrPhoneTitle') }}</h1>

        <template v-if="ok">
          <p class="mc-qr__desc">{{ t('auth.qrPhoneOk') }}</p>
        </template>
        <template v-else-if="failed || !token">
          <p class="mc-qr__error">{{ t('auth.qrPhoneFailed') }}</p>
          <UiButton v-if="logged" theme="primary" block @click="confirm">
            {{ t('auth.qrPhoneRetry') }}
          </UiButton>
          <UiButton v-else theme="primary" block @click="goLogin">
            {{ t('auth.qrPhoneGoLogin') }}
          </UiButton>
        </template>
        <template v-else-if="logged">
          <p class="mc-qr__desc">
            {{ t('auth.qrPhoneDesc', { name: auth.user?.nickname ?? auth.user?.username ?? '…' }) }}
          </p>
          <UiButton theme="primary" size="large" block :loading="confirming" @click="confirm">
            {{ t('auth.qrPhoneBtn') }}
          </UiButton>
        </template>
        <template v-else>
          <p class="mc-qr__desc">{{ t('auth.qrPhoneNeedLogin') }}</p>
          <UiButton theme="primary" block @click="goLogin">{{ t('auth.qrPhoneGoLogin') }}</UiButton>
        </template>
      </div>
    </main>
  </div>
</template>

<style scoped>
/* 与登录页（AuthView）同构：AuthScene 铺底 + 窄档容器 + 品牌行卡片。 */
.mc-qr {
  position: relative;
  min-height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: flex-start;
  padding: 64px var(--mc-gutter) 32px;
  overflow-y: auto;
}

@media (min-width: 480px) {
  .mc-qr {
    justify-content: center;
    padding-block: 32px 48px;
  }
}

.mc-qr__top {
  position: fixed;
  top: var(--mc-sp-4);
  right: var(--mc-gutter);
  z-index: 2;
  display: flex;
  align-items: center;
  padding: var(--mc-sp-1) var(--mc-sp-2);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  border: 1px solid var(--td-component-border);
  box-shadow: var(--mc-shadow-1);
}

.mc-qr__card {
  position: relative;
  z-index: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--mc-sp-4);
  width: 100%;
  padding: var(--mc-sp-6) var(--mc-sp-5) var(--mc-sp-4);
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  text-align: center;
}

@media (min-width: 480px) {
  .mc-qr__card {
    padding: var(--mc-sp-8) var(--mc-sp-6) var(--mc-sp-6);
    box-shadow: var(--mc-elev-2);
  }
}

.mc-qr__brand {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--mc-sp-2);
}

.mc-qr__mark {
  width: 32px;
  height: 32px;
  border-radius: var(--mc-radius-sm);
  flex-shrink: 0;
  display: block;
  box-shadow: 0 0 0 1px var(--mc-hairline);
}

:root[theme-mode='dark'] .mc-qr__mark {
  box-shadow: 0 0 0 1px var(--mc-hairline-strong);
}

.mc-qr__product {
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
  letter-spacing: 0.01em;
  color: var(--td-text-color-secondary);
}

.mc-qr__title {
  margin: 0;
  font-size: var(--mc-fs-heading);
  font-weight: 600;
  line-height: var(--mc-lh-tight);
  letter-spacing: -0.02em;
}

.mc-qr__desc {
  margin: 0;
  font-size: var(--mc-fs-body);
  line-height: var(--mc-lh-normal);
  color: var(--td-text-color-secondary);
  overflow-wrap: anywhere;
  white-space: pre-line;
}

.mc-qr__error {
  margin: 0;
  font-size: var(--mc-fs-body);
  line-height: var(--mc-lh-normal);
  color: var(--td-error-color);
  overflow-wrap: anywhere;
}
</style>

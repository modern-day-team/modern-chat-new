<script setup lang="ts">
/**
 * 统一登录回跳页（/sso/callback，站内 SPA 路由）。
 *
 * 聚合登录中心授权完成后，后端 /api/auth/sso/callback 换到一次性票据，
 * 302 回本页并带 ?ticket=..&redirect=..。这里用票据直接换本站 JWT：
 *   - 成功：applyAuth 后跳 redirect（站内相对路径，后端已校验防开放重定向）；
 *   - 不再要求二次确认：账号与授权范围已在聚合登录中心（login.modern-chat.top）的
 *     同意页展示过；票据由后端绑定发起浏览器的 mc_sso_bind cookie，别人拿到的链接换不了；
 *   - 中心返回 error=..（用户拒绝授权）：提示后回登录页；
 *   - 票据缺失 / 无效 / 已用过：提示后回登录页重新发起。
 * 无论成败都 replace 清掉地址栏里的票据，防止刷新/复制链接重复消费。
 *
 * 视觉与 /login（AuthView）保持一致：同一个 AuthScene 动态背景（光晕/波纹/网格，
 * 由偏好决定）、同一套卡片骨架（品牌行 + 居中标题 + 圆角卡片），这样从登录页跳到
 * 回跳页不会「换了个网站」。
 */
import AuthScene from '@/components/common/AuthScene.vue'
import UiButton from '@/components/ui/UiButton.vue'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from '@/components/ui/feedback'

import { authApi } from '@/core/network/endpoints'
import { useAppI18n } from '@/composables/useAppI18n'
import { useAuthStore } from '@/stores/auth'
import { useSiteStore } from '@/stores/site'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()
const site = useSiteStore()
const { t } = useAppI18n()

const siteName = computed(() => (site.loaded ? site.config.name : t('app.name')))
const faviconUrl = `${import.meta.env.BASE_URL}favicon.ico`

/** 正在用一次性票据换本站登录态 */
const exchanging = ref(true)
/** 票据失效 / 授权被拒：提示后回登录页 */
const failed = ref(false)
let redirectTo = '/chat'

onMounted(async () => {
  const error = typeof route.query.error === 'string' ? route.query.error : ''
  const ticket = typeof route.query.ticket === 'string' ? route.query.ticket : ''
  // 后端 ssoSafeNext 只放行站内相对路径；空值按默认落地页处理
  const redirect =
    typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/')
      ? route.query.redirect
      : '/chat'
  redirectTo = redirect
  if (!ticket || error) {
    failed.value = true
    exchanging.value = false
    return
  }
  try {
    const payload = await authApi.ssoExchange({ ticket })
    // 先摘掉地址栏里的票据：刷新/复制不应再次消费，也不该把凭据留在历史记录里
    await router.replace({ query: { redirect } })
    auth.applyAuth(payload)
    // WS 已改为凭 HttpOnly Cookie 握手（不再把 token 放 URL），而 ssoExchange
    // 响应本身不写 cookie：先打一次带 Authorization 的 /me，让后端补发新账号的
    // mc_auth，避免带着上一个账号的旧 cookie 去连 WS。
    try {
      await auth.fetchMe()
    } catch {
      /* 网络故障时保留登录态，聊天页会自行重试 */
    }
    void MessagePlugin.info({ content: t('auth.ssoLoginOk'), duration: 8_000 })
    await router.replace(redirectTo)
  } catch {
    failed.value = true
    await router.replace({ query: { redirect } })
  } finally {
    exchanging.value = false
  }
})
</script>

<template>
  <div class="sso-page">
    <AuthScene />
    <div class="sso-card" :class="{ 'is-error': failed }">
      <div class="sso-brand">
        <img class="sso-brand__mark" :src="faviconUrl" alt="" width="32" height="32" />
        <span class="sso-brand__product">{{ siteName }}</span>
      </div>

      <!-- 换票据中：环形进度 + 文案，避免出现空白屏 -->
      <template v-if="exchanging">
        <div class="sso-spinner" aria-hidden="true" />
        <h1 class="sso-title">{{ t('auth.ssoLogin') }}</h1>
        <p class="sso-note">{{ t('auth.ssoExchanging') }}</p>
      </template>

      <!-- 票据无效 / 授权被拒 -->
      <template v-else-if="failed">
        <div class="sso-failmark" aria-hidden="true">!</div>
        <h1 class="sso-title">{{ t('auth.ssoLogin') }}</h1>
        <p class="sso-note is-error">{{ t('auth.ssoFailed') }}</p>
        <UiButton theme="primary" block @click="router.replace({ name: 'login' })">
          {{ t('auth.ssoBackLogin') }}
        </UiButton>
      </template>
    </div>
  </div>
</template>

<style scoped>
/* 与 AuthView 的 .auth-page 同构：场景铺底 + 卡片居中，卡片宽度按窄档收敛 */
.sso-page {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  padding: 32px var(--mc-gutter);
  overflow-y: auto;
}

.sso-card {
  position: relative;
  z-index: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--mc-sp-3);
  width: 100%;
  max-width: 392px;
  padding: var(--mc-sp-6) var(--mc-sp-5) var(--mc-sp-5);
  background: var(--td-bg-color-container);
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-lg);
  box-shadow: var(--mc-elev-2);
  animation: sso-card-in var(--mc-dur-slow) var(--mc-ease-out) both;
}

@keyframes sso-card-in {
  from {
    opacity: 0;
    transform: translate3d(0, 12px, 0);
  }
  to {
    opacity: 1;
    transform: translate3d(0, 0, 0);
  }
}

.sso-brand {
  display: flex;
  align-items: center;
  gap: var(--mc-sp-2);
}

.sso-brand__mark {
  width: 32px;
  height: 32px;
  border-radius: var(--mc-radius-sm);
  display: block;
  box-shadow: 0 0 0 1px var(--mc-hairline);
}

:root[theme-mode='dark'] .sso-brand__mark {
  box-shadow: 0 0 0 1px var(--mc-hairline-strong);
}

.sso-brand__product {
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
  letter-spacing: 0.01em;
  color: var(--td-text-color-secondary);
}

.sso-title {
  margin: 0;
  font-size: var(--mc-fs-heading);
  font-weight: 600;
  line-height: var(--mc-lh-tight);
  letter-spacing: -0.02em;
  text-align: center;
}

.sso-note {
  margin: 0;
  font-size: var(--mc-fs-sm);
  line-height: var(--mc-lh-normal);
  color: var(--td-text-color-secondary);
  text-align: center;
}

.sso-note.is-error {
  color: var(--td-error-color);
}

/* ===== 账号信息块：头像 + 昵称 + @用户名 · 邮箱 ===== */
.sso-account {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--mc-sp-2);
  width: 100%;
  padding: var(--mc-sp-4) var(--mc-sp-3);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-secondarycontainer);
  border: 1px solid var(--mc-hairline);
  animation: sso-account-in var(--mc-dur-base) var(--mc-ease-out) 80ms both;
}

@keyframes sso-account-in {
  from {
    opacity: 0;
    transform: scale(0.96);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}

.sso-account__name {
  margin: 0;
  font-size: var(--mc-fs-title);
  font-weight: 600;
  line-height: var(--mc-lh-tight);
  color: var(--td-text-color-primary);
  word-break: break-all;
  text-align: center;
}

.sso-account__meta {
  display: flex;
  align-items: center;
  gap: var(--mc-sp-1);
  margin: 0;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-placeholder);
  word-break: break-all;
  text-align: center;
}

.sso-account__dot {
  opacity: 0.6;
}

/* ===== 切换账号提示：一条低对比度的信息条，不抢主按钮 ===== */
.sso-switch {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--mc-sp-1);
  width: 100%;
  padding: var(--mc-sp-2) var(--mc-sp-3);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-secondarycontainer);
  border: 1px solid var(--mc-hairline);
  font-size: var(--mc-fs-sm);
  line-height: var(--mc-lh-normal);
}

.sso-switch__label {
  color: var(--td-text-color-placeholder);
}

.sso-switch__value {
  color: var(--td-text-color-secondary);
  word-break: break-all;
}

.sso-switch__value.is-next {
  color: var(--td-brand-color);
  font-weight: 600;
}

.sso-switch__arrow {
  color: var(--td-text-color-placeholder);
}

.sso-actions {
  display: flex;
  gap: var(--mc-sp-2);
  width: 100%;
  margin-top: var(--mc-sp-1);
}

/* ===== 换票据中的环形进度 ===== */
.sso-spinner {
  width: 28px;
  height: 28px;
  margin-top: var(--mc-sp-2);
  border-radius: 50%;
  border: 2px solid var(--td-brand-color-3, var(--mc-hairline));
  border-top-color: var(--td-brand-color);
  animation: sso-spin 700ms linear infinite;
}

@keyframes sso-spin {
  to {
    transform: rotate(360deg);
  }
}

/* ===== 失败标记 ===== */
.sso-failmark {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  margin-top: var(--mc-sp-1);
  border-radius: 50%;
  font-size: var(--mc-fs-title);
  font-weight: 700;
  color: var(--td-error-color);
  background: var(--td-error-color-1, var(--td-bg-color-secondarycontainer));
}

@media (prefers-reduced-motion: reduce) {
  .sso-card,
  .sso-account {
    animation: none;
  }
  .sso-spinner {
    animation-duration: 2s;
  }
}
</style>
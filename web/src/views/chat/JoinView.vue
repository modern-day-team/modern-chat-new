<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import AuthScene from '@/components/common/AuthScene.vue'
import AvatarBadge from '@/components/common/AvatarBadge.vue'
import QuickPrefs from '@/components/common/QuickPrefs.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MessagePlugin } from '@/components/ui/feedback'

import { inviteApi, type InviteInfo } from '@/api'
import { useAppI18n } from '@/composables/useAppI18n'
import { GROUP_AVATAR_COLOR } from '@/config/avatar'
import { useConversationsStore } from '@/stores/conversations'
import { useSiteStore } from '@/stores/site'

const route = useRoute()
const router = useRouter()
const convStore = useConversationsStore()
const site = useSiteStore()
const { t, te } = useAppI18n()

/** 与登录页保持同一套品牌资产与背景，邀请页不“换网站” */
const brandIconUrl = `${import.meta.env.BASE_URL}icon-192.png`
const siteName = computed(() => (site.loaded ? site.config.name : t('app.name')))

const token = computed(() => String(route.params.token ?? ''))
const info = ref<InviteInfo | null>(null)
const loading = ref(true)
const joining = ref(false)
const error = ref('')

async function loadInfo() {
  const tk = token.value
  loading.value = true
  error.value = ''
  info.value = null
  try {
    const r = await inviteApi.info(tk)
    // 同一路由复用（/join/A → /join/B）时旧请求可能后到：只接受与当前 token 匹配的结果
    if (token.value !== tk) return
    info.value = r
  } catch (e) {
    if (token.value === tk) error.value = te(e)
  } finally {
    if (token.value === tk) loading.value = false
  }
}

// 路由参数变化时重新拉取：只在 onMounted 拉一次的话，
// 从一条邀请链接跳到另一条会继续显示上一个群的名称与人数
watch(token, () => void loadInfo(), { immediate: true })

async function join() {
  if (joining.value) return
  joining.value = true
  try {
    const r = await inviteApi.join(token.value)
    await convStore.loadConversations()
    await convStore.openConversation(r.convId)
    void MessagePlugin.success(r.alreadyMember ? t('join.alreadyMember') : t('join.ok'))
    await router.push('/chat')
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    joining.value = false
  }
}

function goChat() {
  void router.push('/chat')
}
</script>

<template>
  <div class="mc-join">
    <AuthScene />
    <div class="mc-join__top">
      <QuickPrefs />
    </div>
    <main class="mc-container mc-container--narrow">
      <div class="mc-join__card">
        <div class="mc-join__brand">
          <img class="mc-join__mark" :src="brandIconUrl" alt="" width="32" height="32" />
          <span class="mc-join__product">{{ siteName }}</span>
        </div>
        <h1 class="mc-join__title">{{ t('join.title') }}</h1>

        <div v-if="loading" class="text-placeholder">{{ t('common.loading') }}</div>

        <div v-else-if="info" class="mc-join__group">
          <AvatarBadge
            :name="info.name ?? '#'"
            :src="info.avatar"
            :color="GROUP_AVATAR_COLOR"
            :size="56"
          />
          <div class="mc-join__meta">
            <div class="mc-join__name">{{ info.name || t('join.untitled') }}</div>
            <div class="text-placeholder">
              {{ t('join.members', { n: info.memberCount }) }}
            </div>
          </div>
        </div>

        <p v-if="error" class="mc-join__error">{{ error }}</p>

        <div class="mc-join__actions">
          <!-- 加载失败且没有群信息时，提供内联重试入口 -->
          <UiButton v-if="error && !info" theme="primary" block @click="loadInfo">
            {{ t('admin.retry') }}
          </UiButton>
          <UiButton v-if="info" theme="primary" block size="large" :loading="joining" @click="join">
            {{ t('join.action') }}
          </UiButton>
          <UiButton variant="text" block @click="goChat">{{ t('join.goChat') }}</UiButton>
        </div>
      </div>
    </main>
  </div>
</template>

<style scoped>
/* 与登录页（AuthView）同构：AuthScene 铺底 + 窄档容器 + 品牌行卡片，
   从群邀请链接进入时视觉与 /login 一致，不再是一张裸卡片。 */
.mc-join {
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
  .mc-join {
    justify-content: center;
    padding-block: 32px 48px;
  }
}

.mc-join__top {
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

.mc-join__card {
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
}

@media (min-width: 480px) {
  .mc-join__card {
    padding: var(--mc-sp-8) var(--mc-sp-6) var(--mc-sp-6);
    box-shadow: var(--mc-elev-2);
  }
}

.mc-join__brand {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--mc-sp-2);
}

.mc-join__mark {
  width: 32px;
  height: 32px;
  border-radius: var(--mc-radius-sm);
  flex-shrink: 0;
  display: block;
  box-shadow: 0 0 0 1px var(--mc-hairline);
}

:root[theme-mode='dark'] .mc-join__mark {
  box-shadow: 0 0 0 1px var(--mc-hairline-strong);
}

.mc-join__product {
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
  letter-spacing: 0.01em;
  color: var(--td-text-color-secondary);
}

.mc-join__title {
  margin: 0;
  font-size: var(--mc-fs-heading);
  font-weight: 600;
  line-height: var(--mc-lh-tight);
  letter-spacing: -0.02em;
}

.mc-join__group {
  width: 100%;
  display: flex;
  align-items: center;
  gap: var(--mc-sp-3);
  padding: var(--mc-sp-3);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-secondarycontainer);
}

.mc-join__meta {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--mc-sp-1);
}

.mc-join__name {
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-join__error {
  margin: 0;
  font-size: var(--mc-fs-sm);
  line-height: var(--mc-lh-normal);
  color: var(--td-error-color);
  text-align: center;
  overflow-wrap: anywhere;
}

.mc-join__actions {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: var(--mc-sp-2);
}
</style>

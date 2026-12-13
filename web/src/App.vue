<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'

import MaintenanceView from '@/views/auth/MaintenanceView.vue'
import UiDialogHost from '@/components/ui/UiDialogHost.vue'
import UiMessageHost from '@/components/ui/UiMessageHost.vue'
import { useAuthStore } from '@/stores/auth'
import { useBadgeStore } from '@/stores/badge'
import { useSiteStore } from '@/stores/site'

const site = useSiteStore()
const auth = useAuthStore()
const badge = useBadgeStore()
const route = useRoute()

let pollTimer: ReturnType<typeof setInterval> | undefined

/** 从后台切回前台：立刻补一次配置（轮询在后台是跳过的） */
function onVisible() {
  if (document.visibilityState === 'visible') void site.refresh()
}

onMounted(() => {
  // 站点名 / 注册开关 / 撤回时限等：登录页与聊天区都要用
  void site.load()
  // 维护模式可能在用户在线时被站长打开，每 30 秒探一次，
  // 免得非要用户刷新页面才生效（后端拦截同样实时生效，这里只是让界面跟上）
  pollTimer = setInterval(() => {
    // 后台标签页跳过轮询：既省请求，也避免不可见时仍触发一轮渲染；
    // 切回前台时下面的 visibilitychange 会立刻补一次
    if (document.visibilityState !== 'visible') return
    void site.refresh()
  }, 30_000)
  document.addEventListener('visibilitychange', onVisible)
})

onBeforeUnmount(() => {
  clearInterval(pollTimer)
  document.removeEventListener('visibilitychange', onVisible)
})

// 管理员放行（否则站长把自己也锁在门外），/login 放行（管理员要能登录）
const inMaintenance = computed(
  () =>
    site.loaded &&
    site.config.maintenanceMode &&
    auth.user?.role !== 'admin' &&
    route.path !== '/login',
)

// 浏览器标签页标题：聊天页未读时加 `(N)` 前缀，切走后恢复站点名。
// 免打扰会话不计入——标题是给用户看的提醒，要尊重免打扰。
// 未读总数由会话 store 写入轻量 badge store：入口不再为了一个求和静态引入
// 整个会话状态机（含 WS 帧处理 / E2EE / 分页），登录首屏少下一个 ~17KB gzip 的 chunk。
const unreadBadge = computed(() => badge.unreadTotal)
const docTitle = computed(() => {
  const base = site.config.name || 'ModernChat'
  if (route.path !== '/chat' || unreadBadge.value <= 0) return base
  const n = unreadBadge.value > 99 ? '99+' : String(unreadBadge.value)
  return `(${n}) ${base}`
})

watch(docTitle, (v) => (document.title = v), { immediate: true })
</script>

<template>
  <RouterView v-slot="{ Component }">
    <Transition name="mc-route" mode="out-in">
      <component :is="Component" />
    </Transition>
  </RouterView>
  <!-- 维护页改为固定覆盖层：配置异步到达时不再把整棵 RouterView 换掉（整视口 CLS） -->
  <div v-if="inMaintenance" class="mc-maintenance-layer">
    <MaintenanceView />
  </div>
  <UiMessageHost />
  <UiDialogHost />
</template>

<style scoped>
.mc-maintenance-layer {
  position: fixed;
  inset: 0;
  z-index: 1000;
  overflow: auto;
}
</style>

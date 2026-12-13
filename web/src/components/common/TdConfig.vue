<script setup lang="ts">
import { shallowRef, watch } from 'vue'
import { ConfigProvider } from 'tdesign-vue-next'
import type { GlobalConfigProvider } from 'tdesign-vue-next'

import { loadTDesignLocale } from '@/i18n/tdesign'
import { usePrefsStore } from '@/stores/prefs'

/**
 * TDesign 语言/全局配置的局部提供者。
 *
 * 只包在真正使用 TDesign 组件的路由（认证页、后台）里。旧实现放在 App 根节点，
 * 导致聊天/落地页的入口也要预加载 TDesign core（gzip 约 23.6 KB）。
 * ConfigProvider 渲染的是 Fragment（不产生 DOM），放在视图根 div 内部不会影响布局，
 * 也不会改变路由 Transition 的目标元素。
 */
const prefs = usePrefsStore()
const globalConfig = shallowRef<GlobalConfigProvider | null>(null)

watch(
  () => prefs.lang,
  async (lang) => {
    const cfg = await loadTDesignLocale(lang)
    // 加载期间可能又切了语言：只接受与当前语言一致的结果
    if (prefs.lang === lang) globalConfig.value = cfg
  },
  { immediate: true },
)
</script>

<template>
  <ConfigProvider :global-config="globalConfig ?? undefined">
    <slot />
  </ConfigProvider>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { NConfigProvider } from 'naive-ui'

import { naiveLocale, naiveTheme, naiveThemeOverrides } from './naiveTheme'
import { usePrefsStore } from '@/stores/prefs'

/**
 * Naive UI 语言/主题的局部提供者。
 *
 * 只包在真正使用 Naive UI 组件的路由（认证页、后台）里，避免聊天首屏入口
 * 预加载 NConfigProvider 与语言包；组件按需从 `naive-ui` 具名导入以便 tree-shake。
 * ConfigProvider 不产生额外 DOM，放在视图根 div 内部不影响布局与路由过渡。
 */
const prefs = usePrefsStore()
const locale = computed(() => naiveLocale(prefs.lang))
const theme = computed(() => naiveTheme(prefs.resolvedTheme))
const themeOverrides = computed(() => naiveThemeOverrides(prefs.resolvedTheme))
</script>

<template>
  <NConfigProvider
    :locale="locale.locale"
    :date-locale="locale.dateLocale"
    :theme="theme"
    :theme-overrides="themeOverrides"
  >
    <slot />
  </NConfigProvider>
</template>

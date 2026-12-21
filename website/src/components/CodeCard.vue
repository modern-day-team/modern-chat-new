<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DOMPurify from 'dompurify'

import UiIcon from './UiIcon.vue'

/**
 * 代码块：高亮由调用方传 HTML（站点里只有 2-3 段固定代码，
 * 引 highlight.js 会让体积翻倍，不划算）；复制走 clipboard。
 * v-html 渲染前经 DOMPurify 净化，防止传入内容含 XSS 向量。
 */
const props = withDefaults(
  defineProps<{
    name?: string
    html: string
    /** 复制到剪贴板的纯文本；不传则不显示复制按钮 */
    raw?: string
  }>(),
  { name: '', raw: '' },
)

const { t } = useI18n()
type CopyState = 'idle' | 'done' | 'error'
const state = ref<CopyState>('idle')
let timer: ReturnType<typeof setTimeout> | undefined

const copyLabel = computed(() =>
  state.value === 'done' ? t('copy.done') : state.value === 'error' ? t('copy.error') : t('copy.action'),
)

// 净化 HTML，去除 <script>、事件处理器、javascript: 链接等危险内容
const safeHtml = computed(() => DOMPurify.sanitize(props.html, { USE_PROFILES: { html: true } }))

async function copy() {
  if (!props.raw) return
  try {
    await navigator.clipboard.writeText(props.raw)
    state.value = 'done'
  } catch {
    // 非安全上下文 / 无权限：给出明确反馈，用户可手动选中
    state.value = 'error'
  }
  clearTimeout(timer)
  timer = setTimeout(() => (state.value = 'idle'), 2200)
}

onBeforeUnmount(() => clearTimeout(timer))
</script>

<template>
  <div class="code">
    <div v-if="name || raw" class="code__head">
      <span class="code__name">{{ name }}</span>
      <button
        v-if="raw"
        class="code__copy"
        :class="{ 'is-done': state === 'done', 'is-error': state === 'error' }"
        type="button"
        :aria-label="copyLabel"
        @click="copy"
      >
        <UiIcon :name="state === 'done' ? 'check' : 'copy'" :size="13" />
        {{ copyLabel }}
      </button>
      <span v-if="state !== 'idle'" class="sr-only" role="status">{{ copyLabel }}</span>
    </div>
    <!-- eslint-disable-next-line vue/no-v-html -->
    <pre><code v-html="safeHtml" /></pre>
  </div>
</template>

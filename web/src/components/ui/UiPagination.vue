<script setup lang="ts">
import { computed } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import { ChevronRightIcon } from './icons'
import UiSelect from './UiSelect.vue'

/**
 * 分页条（UnoCSS 实现，替代 Naive NPagination）。
 *
 * 语义沿用旧封装的 `{ page, pageSize, itemCount }` + update 事件，
 * 调用点只关心 current / pageSize / total，不需要改。
 */
const props = withDefaults(
  defineProps<{
    page: number
    pageSize: number
    itemCount: number
    pageSizes?: number[]
  }>(),
  { pageSizes: () => [10, 20, 50, 100] },
)

const emit = defineEmits<{
  'update:page': [page: number]
  'update:pageSize': [size: number]
}>()

const { t } = useAppI18n()

const pageCount = computed(() => Math.max(1, Math.ceil(props.itemCount / props.pageSize)))
const clampedPage = computed(() => Math.min(Math.max(1, props.page), pageCount.value))

/**
 * 页码窗口：首尾恒在，当前页两侧各留 1 页，中间折叠为省略号，最多 7 格。
 * 只有 7 格上限才能保证「当前页靠右时尾巴不会把首格挤掉」。
 */
const pageItems = computed<(number | 'gap')[]>(() => {
  const total = pageCount.value
  const current = Math.min(clampedPage.value, total)
  const span = 7
  if (total <= span) return Array.from({ length: total }, (_, i) => i + 1)

  // 靠两端时把窗口补满 span 格，避免出现「1 2 3 … 10」这种只剩三格的空档
  let start: number
  let end: number
  if (current <= 3) {
    start = 2
    end = span - 2
  } else if (current >= total - 2) {
    start = total - (span - 3)
    end = total - 1
  } else {
    start = current - 1
    end = current + 1
  }

  const items: (number | 'gap')[] = [1]
  if (start > 2) items.push('gap')
  for (let i = start; i <= end; i += 1) items.push(i)
  if (end < total - 1) items.push('gap')
  items.push(total)
  return items
})

const sizeOptions = computed(() =>
  props.pageSizes.map((n) => ({ label: `${n} ${t('common.perPage')}`, value: n })),
)

function go(target: number) {
  const page = Math.min(Math.max(1, target), pageCount.value)
  if (page !== props.page) emit('update:page', page)
}

function onSizeChange(value: string | number) {
  emit('update:pageSize', Number(value))
}

const arrowCls = (disabled: boolean) => [
  'inline-flex items-center justify-center w-7 h-7 rounded-md border-none bg-transparent transition-colors',
  disabled ? 'text-ink-4 cursor-not-allowed' : 'text-ink-2 cursor-pointer hover:bg-hover hover:text-ink',
]

const pageCls = (active: boolean) => [
  'inline-flex items-center justify-center min-w-7 h-7 px-1.5 rounded-md border-none text-[12px] transition-colors tabular-nums',
  active ? 'bg-brand text-white font-semibold' : 'bg-transparent text-ink-2 cursor-pointer hover:bg-hover hover:text-ink',
]
</script>

<template>
  <nav class="flex items-center justify-end gap-1 flex-wrap" :aria-label="t('common.pagination')">
    <button
      type="button"
      :class="arrowCls(clampedPage <= 1)"
      :disabled="clampedPage <= 1"
      :aria-label="t('common.prevPage')"
      @click="go(clampedPage - 1)"
    >
      <ChevronRightIcon class="text-[14px] rotate-180" />
    </button>

    <template v-for="(item, i) in pageItems" :key="typeof item === 'number' ? 'p' + item : 'gap' + i">
      <span v-if="item === 'gap'" class="inline-flex items-center justify-center w-7 h-7 text-[12px] text-ink-3">…</span>
      <button
        v-else
        type="button"
        :class="pageCls(item === clampedPage)"
        :aria-current="item === clampedPage ? 'page' : undefined"
        @click="go(item)"
      >
        {{ item }}
      </button>
    </template>

    <button
      type="button"
      :class="arrowCls(clampedPage >= pageCount)"
      :disabled="clampedPage >= pageCount"
      :aria-label="t('common.nextPage')"
      @click="go(clampedPage + 1)"
    >
      <ChevronRightIcon class="text-[14px]" />
    </button>

    <UiSelect
      class="w-[120px] ml-1"
      size="small"
      :model-value="pageSize"
      :options="sizeOptions"
      @update:model-value="onSizeChange"
    />
  </nav>
</template>
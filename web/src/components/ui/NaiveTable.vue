<script setup lang="ts">
/**
 * 后台表格封装：用 Naive UI 的 NDataTable + NPagination 承载。
 *
 * 为什么包一层：
 * - 后台列定义沿用 `colKey / title / width` 形状，单元格仍用 Vue 具名插槽
 *   （`<template #ops="{ row }">`），替换组件库时不用把大量模板改写成 render 函数；
 * - 分页沿用 `{ current, pageSize, total }` + `page-change` 语义，调用点零改动。
 */
import { computed, useSlots } from 'vue'
import {
  NDataTable,
  NPagination,
  type DataTableColumns,
  type DataTableRowKey,
} from 'naive-ui'

interface McTableColumn {
  colKey?: string
  key?: string
  title: string
  width?: number
  align?: 'left' | 'center' | 'right'
  ellipsis?: boolean
}

interface McTablePagination {
  current: number
  pageSize: number
  total: number
}

const props = withDefaults(
  defineProps<{
    data: object[]
    columns: McTableColumn[]
    rowKey?: string
    loading?: boolean
    pagination?: McTablePagination
    pageSizes?: number[]
  }>(),
  { rowKey: 'id', loading: false, pageSizes: () => [10, 20, 50, 100] },
)

const emit = defineEmits<{
  (e: 'page-change', info: { current: number; pageSize: number }): void
  (e: 'row-click', ctx: { row: unknown; event: MouseEvent; index: number }): void
}>()

const slots = useSlots()

const tableData = computed(() => props.data as Record<string, unknown>[])

const naiveColumns = computed<DataTableColumns>(() =>
  props.columns.map((c) => {
    const key = c.colKey ?? c.key ?? ''
    return {
      key,
      title: c.title,
      width: c.width,
      align: c.align,
      ellipsis: c.ellipsis ? { tooltip: true } : undefined,
      render: (row: Record<string, unknown>) => {
        const slot = slots[key]
        if (slot) return slot({ row })
        const value = row[key]
        return value === null || value === undefined ? '' : String(value)
      },
    }
  }),
)

let missingKeyWarned = false

function rowKeyFn(row: Record<string, unknown>): DataTableRowKey {
  const value = row[props.rowKey]
  if (typeof value === 'string' || typeof value === 'number') return value
  if (!missingKeyWarned) {
    missingKeyWarned = true
    console.warn(`[NaiveTable] 行数据缺少唯一键 "${props.rowKey}"，已回退为行索引作为 rowKey`)
  }
  const index = tableData.value.indexOf(row)
  return `__mc_row_${index >= 0 ? index : 0}`
}

function rowProps(row: Record<string, unknown>, index: number) {
  return {
    onClick: (event: MouseEvent) => emit('row-click', { row, event, index }),
  }
}

function onPageChange(current: number) {
  if (!props.pagination) return
  emit('page-change', { current, pageSize: props.pagination.pageSize })
}

function onPageSizeChange(pageSize: number) {
  emit('page-change', { current: 1, pageSize })
}
</script>

<template>
  <div class="mc-ntable">
    <NDataTable
      :columns="naiveColumns"
      :data="tableData"
      :loading="loading"
      :row-key="rowKeyFn"
      :row-props="rowProps"
      :bordered="false"
      size="small"
    >
      <template #empty>
        <slot name="empty">
          <span class="text-placeholder">—</span>
        </slot>
      </template>
    </NDataTable>

    <div v-if="pagination" class="mc-ntable__pager">
      <NPagination
        :page="pagination.current"
        :page-size="pagination.pageSize"
        :item-count="pagination.total"
        :page-sizes="pageSizes"
        size="small"
        show-size-picker
        @update:page="onPageChange"
        @update:page-size="onPageSizeChange"
      />
    </div>
  </div>
</template>

<style scoped>
.mc-ntable__pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
}
</style>
